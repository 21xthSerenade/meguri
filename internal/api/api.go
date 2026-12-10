// Package api is the v0.3.0 HTTP surface: the OpenAI-compatible /v1
// proxy (chat, responses, models, plus capability-gated embeddings /
// image / audio / video / search / fetch) and the localhost dashboard
// API (/api/v3/*).
//
// Localhost-only by design: every request from a non-loopback address
// is rejected with 403 before any handler runs, so a running Meguri
// never exposes accounts or keys on the LAN. The dashboard has no
// separate login in the Core slice; local access IS the authentication,
// exactly like the v0.2.1 dashboard.
package api

import (
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/21xthSerenade/meguri/internal/accounts"
	"github.com/21xthSerenade/meguri/internal/agent"
	"github.com/21xthSerenade/meguri/internal/app"
	"github.com/21xthSerenade/meguri/internal/auth"
	"github.com/21xthSerenade/meguri/internal/chat"
	"github.com/21xthSerenade/meguri/internal/mdns"
	"github.com/21xthSerenade/meguri/internal/memory"
	"github.com/21xthSerenade/meguri/internal/mitm"
	"github.com/21xthSerenade/meguri/internal/observability"
	"github.com/21xthSerenade/meguri/internal/providers"
	"github.com/21xthSerenade/meguri/internal/proxy"
	"github.com/21xthSerenade/meguri/internal/router"
	"github.com/21xthSerenade/meguri/internal/tokensaver"
)

// Server is the HTTP server for one Engine.
type Server struct {
	Engine   *router.Engine
	Accounts *accounts.Service
	App      *app.App
	Logger   *observability.Logger
	// Memory is the shared-memory service (v0.3.0 Memory slice).
	// Nil means memory is not wired: chat works exactly as before
	// and the /api/v3/memory/* endpoints answer 503.
	Memory *memory.Service
	// Agent is the Agent Mode service (v0.3.0 Agent Mode slice).
	// Nil means agent mode is not wired: the /api/v3/agent/*
	// endpoints answer 503 and chat works exactly as before.
	Agent *agent.Service
	// Auth is the local-auth service (v0.3.0 Auth/Sync slice).
	// Nil means auth is not wired: the /api/v3/auth/* endpoints
	// answer 503 and the dashboard gate stays open. When wired and
	// a local account exists, /api/v3/* (except /api/v3/auth/* and
	// /api/v3/health) requires a session; /v1/* stays localhost-only.
	Auth *auth.Service
	// Chat is the chat-persistence service (v0.3.0, Gap 5).
	// Nil means chat persistence is not wired: the /api/v3/chats/*
	// and /api/v3/compare endpoints answer 503 and /v1 chat works
	// exactly as before (nothing persisted).
	Chat *chat.Service
	// OAuthCfg is the OAuth login config (v0.3.0, Gap 2): BYO
	// client ids from meguri.yaml + the localhost redirect base.
	// Nil means OAuth login is not wired: the /api/v3/oauth/*
	// endpoints still answer, but browser flows have no redirect
	// base and BYO providers report oauth_not_configured.
	OAuthCfg   *OAuthFlowConfig
	oauthFlows *oauthFlowStore
	// AllowLAN (v0.3.0, Gap 3): set by `meguri serve3 --allow-lan`.
	// When false (default) only loopback remotes are served, exactly
	// as before. When true, private-LAN remotes (RFC 1918 /
	// link-local) are also served so a second phone on the same
	// Wi-Fi can pair/sync; public remotes are still rejected, and
	// the auth gate still requires a session for /api/v3/* once a
	// local account exists.
	AllowLAN bool
	// Proxy is the live Proxy Pools service (v0.3.1). Nil means the
	// feature is unavailable; the /api/v3/proxy handlers still
	// answer from the persisted config when a DB is present.
	Proxy *proxy.Service
	// MITM is the live MITM Bridge service (v0.3.1). Nil means the
	// bridge is not wired: status still answers from the persisted
	// config, but enabling returns 503.
	MITM *mitm.Service
	// Discovery is the mDNS LAN discovery service (C27, v0.3.1).
	// Nil means discovery is not wired: the /api/v3/auth/pair/discover
	// endpoints still answer, but with available:false, and pair/lan
	// reports no peers. Browsing never advertises anything; the
	// service only announces this device when serve3 started it
	// with --allow-lan on a LAN address.
	Discovery *mdns.Service
}

// SetAllowLAN enables (or disables) private-LAN remotes.
func (s *Server) SetAllowLAN(allow bool) { s.AllowLAN = allow }

// SetDiscovery wires the mDNS LAN discovery service (C27, v0.3.1).
func (s *Server) SetDiscovery(svc *mdns.Service) { s.Discovery = svc }

// SetMemory wires the shared-memory service after construction.
// NewServer's signature is unchanged so existing tests keep working.
func (s *Server) SetMemory(svc *memory.Service) { s.Memory = svc }

// NewServer builds a Server. engine, accounts and logger are required.
func NewServer(engine *router.Engine, accts *accounts.Service, a *app.App, logger *observability.Logger) (*Server, error) {
	if engine == nil {
		return nil, fmt.Errorf("api: engine is required")
	}
	if accts == nil {
		return nil, fmt.Errorf("api: accounts service is required")
	}
	if logger == nil {
		return nil, fmt.Errorf("api: logger is required")
	}
	return &Server{Engine: engine, Accounts: accts, App: a, Logger: logger, oauthFlows: newOAuthFlowStore()}, nil
}

// Handler returns the full route table wrapped in the localhost-only
// middleware.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	// OpenAI-compatible /v1.
	mux.HandleFunc("POST /v1/chat/completions", s.handleChatCompletions)
	mux.HandleFunc("POST /v1/responses", s.handleResponses)
	mux.HandleFunc("POST /v1/messages", s.handleAnthropicMessages)
	// Gemini's real path is /v1beta/models/{model}:generateContent,
	// which Go's ServeMux cannot express (a wildcard must end the
	// segment), so register the prefix and parse the model in the
	// handler.
	mux.HandleFunc("POST /v1beta/models/", s.handleGeminiGenerate)
	mux.HandleFunc("GET /v1/models", s.handleModels)
	mux.HandleFunc("POST /v1/embeddings", s.handleEmbeddings)
	mux.HandleFunc("POST /v1/images/generations", s.handleImages)
	mux.HandleFunc("POST /v1/audio/transcriptions", s.handleTranscriptions)
	mux.HandleFunc("POST /v1/audio/speech", s.handleSpeech)
	mux.HandleFunc("POST /v1/videos", s.handleVideos)
	mux.HandleFunc("GET /v1/videos/{id}", s.handleVideoStatus)
	mux.HandleFunc("POST /v1/search", s.handleUnsupported(providers.CapSearch))
	mux.HandleFunc("POST /v1/fetch", s.handleFetch)
	// Dashboard API.
	mux.HandleFunc("GET /api/v3/health", s.handleHealth)
	mux.HandleFunc("GET /api/v3/providers", s.handleProviders)
	mux.HandleFunc("GET /api/v3/accounts", s.handleAccounts)
	mux.HandleFunc("POST /api/v3/accounts", s.handleAddAccount)
	mux.HandleFunc("PATCH /api/v3/accounts/{id}", s.handlePatchAccount)
	mux.HandleFunc("PATCH /api/v3/providers/{id}", s.handlePatchProvider)
	mux.HandleFunc("PATCH /api/v3/providers/{id}/advanced", s.handlePatchProvider)
	mux.HandleFunc("GET /api/v3/activity", s.handleActivity)
	mux.HandleFunc("GET /api/v3/models", s.handleModelsV3)
	mux.HandleFunc("DELETE /api/v3/accounts/{id}", s.handleDeleteAccount)
	mux.HandleFunc("POST /api/v3/accounts/{id}/test", s.handleTestAccount)
	mux.HandleFunc("POST /api/v3/accounts/{id}/models", s.handleAccountModel)
	mux.HandleFunc("GET /api/v3/quota", s.handleQuota)
	mux.HandleFunc("POST /api/v3/quota/manual", s.handleQuotaManual)
	mux.HandleFunc("POST /api/v3/quota/refresh", s.handleQuotaRefresh)
	mux.HandleFunc("GET /api/v3/budget", s.handleBudget)
	mux.HandleFunc("POST /api/v3/budget", s.handleBudgetPost)
	mux.HandleFunc("GET /api/v3/pricing", s.handlePricing)
	mux.HandleFunc("POST /api/v3/pricing/refresh", s.handlePricingRefresh)
	mux.HandleFunc("POST /api/v3/pricing/manual", s.handlePricingManual)
	mux.HandleFunc("GET /api/v3/rotation", s.handleRotation)
	mux.HandleFunc("POST /api/v3/rotation", s.handleRotationPost)
	mux.HandleFunc("GET /api/v3/combos", s.handleCombos)
	mux.HandleFunc("POST /api/v3/combos", s.handleCombos)
	mux.HandleFunc("DELETE /api/v3/combos/{id}", s.handleComboDelete)
	mux.HandleFunc("POST /api/v3/combos/{id}/use", s.handleComboUse)
	mux.HandleFunc("POST /api/v3/models/sync", s.handleModelSync)
	// Shared memory (v0.3.0 Memory slice).
	mux.HandleFunc("GET /api/v3/memory", s.handleMemoryList)
	mux.HandleFunc("POST /api/v3/memory", s.handleMemoryCreate)
	mux.HandleFunc("PATCH /api/v3/memory/{id}", s.handleMemoryPatch)
	mux.HandleFunc("DELETE /api/v3/memory/{id}", s.handleMemoryDelete)
	mux.HandleFunc("POST /api/v3/memory/bulk-archive", s.handleMemoryBulkArchive)
	mux.HandleFunc("GET /api/v3/memory/export", s.handleMemoryExport)
	mux.HandleFunc("GET /api/v3/memory/events", s.handleMemoryEvents)
	mux.HandleFunc("POST /api/v3/memory/events/{id}/review", s.handleMemoryEventReview)
	mux.HandleFunc("POST /api/v3/memory/keeper/run", s.handleMemoryKeeperRun)
	mux.HandleFunc("GET /api/v3/memory/keeper/runs", s.handleMemoryKeeperRuns)
	mux.HandleFunc("GET /api/v3/memory/settings", s.handleMemorySettingsGet)
	mux.HandleFunc("POST /api/v3/memory/settings", s.handleMemorySettingsPost)
	// Agent Mode (v0.3.0 Agent Mode slice).
	mux.HandleFunc("POST /api/v3/agent/detect", s.handleAgentDetect)
	mux.HandleFunc("POST /api/v3/agent/runs", s.handleAgentCreateRun)
	mux.HandleFunc("GET /api/v3/agent/runs", s.handleAgentListRuns)
	mux.HandleFunc("GET /api/v3/agent/runs/{id}", s.handleAgentGetRun)
	mux.HandleFunc("POST /api/v3/agent/runs/{id}/permission", s.handleAgentPermission)
	mux.HandleFunc("POST /api/v3/agent/runs/{id}/execute", s.handleAgentExecute)
	mux.HandleFunc("GET /api/v3/agent/runs/{id}/preview", s.handleAgentPreview)
	mux.HandleFunc("GET /api/v3/agent/integrations", s.handleAgentListIntegrations)
	mux.HandleFunc("POST /api/v3/agent/integrations", s.handleAgentConnect)
	mux.HandleFunc("DELETE /api/v3/agent/integrations/{host}", s.handleAgentDisconnect)
	mux.HandleFunc("POST /api/v3/agent/integrations/{host}/test", s.handleAgentTestIntegration)
	mux.HandleFunc("GET /api/v3/agent/integrations/{host}/issues", s.handleAgentListIssues)
	mux.HandleFunc("POST /api/v3/agent/integrations/{host}/pulls", s.handleAgentCreatePR)
	mux.HandleFunc("POST /api/v3/agent/integrations/{host}/oauth/start", s.handleAgentGitOAuthStart)
	mux.HandleFunc("POST /api/v3/agent/integrations/{host}/oauth/callback", s.handleAgentGitOAuthCallback)
	// OAuth login flows (v0.3.0, Gap 2): browser PKCE start +
	// paste-callback fallback, device flow start/poll/QR.
	mux.HandleFunc("POST /api/v3/oauth/start", s.handleOAuthStart)
	mux.HandleFunc("POST /api/v3/oauth/callback", s.handleOAuthCallback)
	mux.HandleFunc("POST /api/v3/oauth/device/poll", s.handleOAuthDevicePoll)
	mux.HandleFunc("GET /api/v3/oauth/device/qr", s.handleOAuthDeviceQR)
	// Chat persistence, model comparison, attachments (Gap 5).
	mux.HandleFunc("GET /api/v3/chats", s.handleChatsList)
	mux.HandleFunc("POST /api/v3/chats", s.handleChatsCreate)
	mux.HandleFunc("GET /api/v3/chats/{id}", s.handleChatGet)
	mux.HandleFunc("PATCH /api/v3/chats/{id}", s.handleChatPatch)
	mux.HandleFunc("DELETE /api/v3/chats/{id}", s.handleChatDelete)
	mux.HandleFunc("GET /api/v3/chats/{id}/messages", s.handleChatMessagesList)
	mux.HandleFunc("POST /api/v3/chats/{id}/messages", s.handleChatMessagesCreate)
	mux.HandleFunc("PATCH /api/v3/chats/{id}/messages/{message_id}", s.handleChatMessagePatch)
	mux.HandleFunc("POST /api/v3/chats/{id}/attachments", s.handleChatAttachmentUpload)
	mux.HandleFunc("DELETE /api/v3/attachments/{id}", s.handleAttachmentDelete) // C33 per-item delete
	mux.HandleFunc("POST /api/v3/compare", s.handleCompare)
	// Local auth + sync (v0.3.0 Auth/Sync slice).
	mux.HandleFunc("GET /api/v3/auth/status", s.handleAuthStatus)
	mux.HandleFunc("GET /api/v3/auth/me", s.handleAuthMe)
	mux.HandleFunc("POST /api/v3/auth/register", s.handleAuthRegister)
	mux.HandleFunc("POST /api/v3/auth/login", s.handleAuthLogin)
	mux.HandleFunc("POST /api/v3/auth/logout", s.handleAuthLogout)
	mux.HandleFunc("POST /api/v3/auth/password", s.handleAuthPassword)
	mux.HandleFunc("POST /api/v3/auth/seed", s.handleAuthSeed)
	mux.HandleFunc("POST /api/v3/auth/seed/regenerate", s.handleAuthSeedRegenerate)
	mux.HandleFunc("POST /api/v3/auth/recover", s.handleAuthRecover)
	mux.HandleFunc("POST /api/v3/auth/pair/generate", s.handleAuthPairGenerate)
	mux.HandleFunc("GET /api/v3/auth/pair/status", s.handleAuthPairStatus)
	mux.HandleFunc("GET /api/v3/auth/pair/qr", s.handleAuthPairQR)
	mux.HandleFunc("/api/v3/auth/pair/redeem", s.handleAuthPairRedeem) // POST + OPTIONS (CORS preflight from a second device)
	mux.HandleFunc("POST /api/v3/auth/backup/export", s.handleAuthBackupExport)
	mux.HandleFunc("POST /api/v3/auth/backup/import", s.handleAuthBackupImport)
	mux.HandleFunc("POST /api/v3/auth/backups/reencrypt", s.handleAuthBackupsReencrypt) // C19
	mux.HandleFunc("GET /api/v3/auth/backups", s.handleAuthBackupsList)                 // C19
	mux.HandleFunc("GET /api/v3/auth/email/settings", s.handleAuthEmailSettingsGet)     // C22
	mux.HandleFunc("POST /api/v3/auth/email/settings", s.handleAuthEmailSettingsPost)   // C22
	mux.HandleFunc("POST /api/v3/auth/email/test", s.handleAuthEmailTest)               // C22
	mux.HandleFunc("GET /api/v3/auth/sync/status", s.handleAuthSyncStatus)              // C24
	mux.HandleFunc("POST /api/v3/auth/sync/backup-now", s.handleAuthSyncBackupNow)      // C24
	mux.HandleFunc("GET /api/v3/auth/pair/lan", s.handleAuthPairLAN)                    // C27
	mux.HandleFunc("/api/v3/auth/pair/discover", s.handleAuthPairDiscover)              // C27 (GET cached peers, POST scans)
	// Format Translator, Token Saver, Proxy Pools, Tunnel, updates (v0.3.1).
	mux.HandleFunc("GET /api/v3/translator/settings", s.handleTranslatorSettings)
	mux.HandleFunc("POST /api/v3/translator/settings", s.handleTranslatorSettings)
	mux.HandleFunc("POST /api/v3/translator/translate", s.handleTranslatorTranslate)
	mux.HandleFunc("GET /api/v3/tokensaver", s.handleTokenSaver)
	mux.HandleFunc("POST /api/v3/tokensaver", s.handleTokenSaver)
	mux.HandleFunc("GET /api/v3/proxy", s.handleProxy)
	mux.HandleFunc("POST /api/v3/proxy", s.handleProxy)
	mux.HandleFunc("POST /api/v3/proxy/test", s.handleProxyTest)
	mux.HandleFunc("GET /api/v3/mitm", s.handleMITM)
	mux.HandleFunc("POST /api/v3/mitm", s.handleMITM)
	mux.HandleFunc("GET /api/v3/mitm/ca", s.handleMITMCA)
	mux.HandleFunc("POST /api/v3/mitm/ca", s.handleMITMCA)
	mux.HandleFunc("GET /api/v3/tunnel", s.handleTunnel)
	mux.HandleFunc("POST /api/v3/tunnel", s.handleTunnel)
	mux.HandleFunc("GET /api/v3/updates", s.handleUpdates)
	return s.localhostOnly(s.authGate(mux), s.Logger)
}

// authGate requires a dashboard session once a local account exists.
//
//   - No auth service wired, or no local account on the device: open,
//     exactly like before (login is optional; the app works offline).
//   - /api/v3/auth/*, /api/v3/health and /v1/* are always public:
//     the UI needs the auth endpoints to show the login gate, and
//     /v1 is the local API whose auth is loopback-only by design.
//   - Everything else under /api/v3/* needs a valid session cookie
//     (or Authorization: Bearer) and answers 401 auth_required
//     without one.
func (s *Server) authGate(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.Auth == nil {
			next.ServeHTTP(w, r)
			return
		}
		path := r.URL.Path
		if strings.HasPrefix(path, "/api/v3/auth/") || path == "/api/v3/health" || strings.HasPrefix(path, "/v1/") {
			next.ServeHTTP(w, r)
			return
		}
		has, err := s.Auth.HasUser(r.Context())
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal", err.Error())
			return
		}
		if !has {
			next.ServeHTTP(w, r)
			return
		}
		if _, err := s.Auth.ValidateSession(r.Context(), auth.SessionTokenFromRequest(r)); err != nil {
			writeError(w, http.StatusUnauthorized, "auth_required", "sign in to use the dashboard")
			return
		}
		next.ServeHTTP(w, r)
	})
}

// remoteAllowed is the localhost/LAN rule behind localhostOnly:
// loopback always, private/link-local only when allowLAN is set,
// anything else never.
func remoteAllowed(ip net.IP, allowLAN bool) bool {
	if ip == nil {
		return false
	}
	if ip.IsLoopback() {
		return true
	}
	return allowLAN && (ip.IsPrivate() || ip.IsLinkLocalUnicast())
}

// localhostOnly rejects every request whose remote address is not a
// loopback address (127.0.0.0/8 or ::1) — or, with --allow-lan, not a
// private-LAN address either.
func (s *Server) localhostOnly(next http.Handler, logger *observability.Logger) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host, _, err := net.SplitHostPort(r.RemoteAddr)
		if err != nil {
			host = r.RemoteAddr
		}
		ip := net.ParseIP(host)
		if !remoteAllowed(ip, s.AllowLAN) {
			logger.Warn("rejected non-localhost request", observability.F("remote", r.RemoteAddr), observability.F("path", r.URL.Path))
			writeError(w, http.StatusForbidden, "forbidden", "meguri only serves localhost (pass --allow-lan to open the local network)")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, map[string]any{
		"error": map[string]any{"code": code, "message": message, "type": "meguri_error"},
	})
}

// --- /v1: OpenAI-compatible chat ---

type chatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type chatCompletionsRequest struct {
	Model    string        `json:"model"`
	Messages []chatMessage `json:"messages"`
	// ChatID persists both turns of this request to the chat (Gap 5).
	// Empty means an unpersisted one-off call, exactly as before.
	ChatID string `json:"chat_id"`
	// AttachmentIDs links uploaded files to this turn; the files'
	// extracted text / image parts are included in the last user
	// turn sent upstream. Requires ChatID.
	AttachmentIDs []string `json:"attachment_ids"`
	Temperature   *float64 `json:"temperature"`
	MaxTokens     *int     `json:"max_tokens"`
	Stream        bool     `json:"stream"`
}

func (s *Server) handleChatCompletions(w http.ResponseWriter, r *http.Request) {
	raw, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "could not read body: "+err.Error())
		return
	}
	// Auto-translator (v0.3.1): when enabled and the body is not
	// OpenAI-shaped, translate in, route, and answer in the same
	// format. serveTranslatedChat returns true when it answered.
	if s.serveTranslatedChat(w, r, raw) {
		return
	}
	var req chatCompletionsRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "invalid JSON body: "+err.Error())
		return
	}
	if len(req.Messages) == 0 {
		writeError(w, http.StatusBadRequest, "invalid_request", "messages must not be empty")
		return
	}
	model := strings.TrimSpace(req.Model)
	if model == "" {
		model = "auto"
	}
	if len(req.AttachmentIDs) > 0 && strings.TrimSpace(req.ChatID) == "" {
		writeError(w, http.StatusBadRequest, "invalid_request", "attachment_ids requires chat_id")
		return
	}
	chatReq := providers.ChatRequest{
		Model:       model,
		Temperature: req.Temperature,
		MaxTokens:   req.MaxTokens,
		Stream:      req.Stream,
	}
	for _, m := range req.Messages {
		chatReq.Messages = append(chatReq.Messages, providers.Message{Role: m.Role, Content: m.Content})
	}
	// Attachments: the last user turn sent upstream carries the
	// extracted text / image parts; the stored user message keeps
	// the original text + attachment ids.
	userContent := lastUserContent(chatReq.Messages)
	chatReq.Messages = s.withAttachmentContext(r.Context(), req.ChatID, chatReq.Messages, req.AttachmentIDs)
	// Shared memory: prepend one system block with retrieved facts
	// for the last user message (a new slice; stored messages are
	// untouched). Streams receive the same augmented request.
	chatReq.Messages = s.memoryContextFor(r.Context(), chatReq.Messages)
	// Token Saver (v0.3.1): RTK compresses old turns and Caveman
	// adds a terse system prompt, only when enabled in Settings.
	// The stored user turn keeps the original text.
	var tsStats tokensaver.Stats
	chatReq.Messages, tsStats = s.tokenSaverApply(r.Context(), chatReq.Messages)
	ctx := r.Context()
	// Persist the user turn before calling upstream, so the prompt
	// survives even if the model call fails.
	_ = s.persistUserMessage(ctx, req.ChatID, userContent, req.AttachmentIDs)
	if req.Stream {
		s.handleChatStream(w, r, model, chatReq, req.ChatID)
		return
	}
	res, err := s.Engine.Chat(ctx, model, chatReq)
	if err != nil {
		s.persistAssistantMessage(ctx, req.ChatID, "error", err.Error(), "", "", model, providers.Usage{}, -1)
		s.writeRouterError(w, err)
		return
	}
	if len(res.Tries) > 0 {
		last := res.Tries[len(res.Tries)-1]
		s.persistAssistantMessage(ctx, req.ChatID, "assistant", res.Response.Content, res.Response.Provider, last.AccountID, res.Response.Model, res.Response.Usage, s.quotaPercentFor(res))
	} else {
		s.persistAssistantMessage(ctx, req.ChatID, "assistant", res.Response.Content, res.Response.Provider, "", res.Response.Model, res.Response.Usage, s.quotaPercentFor(res))
	}
	// Front-AI auto-write: candidate facts from the user's message
	// AND the assistant's reply become unreviewed proposals (never
	// applied silently).
	s.extractMemoryProposals(ctx, userContent, res.Response.Content)
	// C17: /v1 clients get the same Agent Mode auto-detect the UI
	// chat has, so an agent prompt is flagged instead of being
	// answered as plain chat.
	meta := meguriMeta(s.Engine, res)
	meta["agent"] = agentDetectionMeta(chatReq.Messages)
	if tsStats.Applied {
		meta["tokensaver"] = tsStats
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"id":      "chatcmpl-" + newRequestID(),
		"object":  "chat.completion",
		"created": time.Now().Unix(),
		"model":   res.Response.Model,
		"choices": []any{map[string]any{
			"index": 0,
			"message": map[string]any{
				"role":    "assistant",
				"content": res.Response.Content,
			},
			"finish_reason": "stop",
		}},
		"usage": map[string]any{
			"prompt_tokens":     res.Response.Usage.PromptTokens,
			"completion_tokens": res.Response.Usage.CompletionTokens,
			"total_tokens":      res.Response.Usage.TotalTokens,
		},
		"meguri": meta,
	})
}

// handleChatStream streams SSE chunks. The response headers are sent
// before the first upstream chunk; a mid-stream upstream failure ends
// the stream with an error event instead of switching models. When
// chatID is set, the finished assistant turn is persisted after the
// stream ends (the UI reloads the chat's messages then, so it picks
// up the server ids).
func (s *Server) handleChatStream(w http.ResponseWriter, r *http.Request, model string, chatReq providers.ChatRequest, chatID string) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, http.StatusInternalServerError, "internal", "streaming is not supported by this server")
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.WriteHeader(http.StatusOK)
	id := "chatcmpl-" + newRequestID()
	created := time.Now().Unix()
	var streamed strings.Builder
	flush := func(payload any) {
		raw, _ := json.Marshal(payload)
		fmt.Fprintf(w, "data: %s\n\n", raw)
		flusher.Flush()
	}
	res, err := s.Engine.ChatStream(r.Context(), model, chatReq, func(c providers.StreamChunk) error {
		streamed.WriteString(c.Content)
		chunk := map[string]any{
			"id":      id,
			"object":  "chat.completion.chunk",
			"created": created,
			"model":   c.Model,
			"choices": []any{map[string]any{
				"index":         0,
				"delta":         map[string]any{"role": "assistant", "content": c.Content},
				"finish_reason": nil,
			}},
		}
		if c.Done {
			chunk["choices"] = []any{map[string]any{
				"index":         0,
				"delta":         map[string]any{},
				"finish_reason": "stop",
			}}
			if c.Usage != nil {
				chunk["usage"] = map[string]any{
					"prompt_tokens":     c.Usage.PromptTokens,
					"completion_tokens": c.Usage.CompletionTokens,
					"total_tokens":      c.Usage.TotalTokens,
				}
			}
		}
		flush(chunk)
		return nil
	})
	if err != nil {
		s.persistAssistantMessage(r.Context(), chatID, "error", err.Error(), "", "", model, providers.Usage{}, -1)
		flush(map[string]any{"error": map[string]any{"code": "upstream_error", "message": err.Error()}})
		return
	}
	// The engine's stream Result carries no content, so the handler
	// accumulates the chunks it flushed.
	content := streamed.String()
	if len(res.Tries) > 0 {
		last := res.Tries[len(res.Tries)-1]
		s.persistAssistantMessage(r.Context(), chatID, "assistant", content, res.Response.Provider, last.AccountID, res.Response.Model, res.Response.Usage, s.quotaPercentFor(res))
	} else {
		s.persistAssistantMessage(r.Context(), chatID, "assistant", content, res.Response.Provider, "", res.Response.Model, res.Response.Usage, s.quotaPercentFor(res))
	}
	// Front-AI auto-write (same as the non-stream path).
	s.extractMemoryProposals(r.Context(), lastUserContent(chatReq.Messages), content)
	// The UI slice needs the same serving-account metadata on streams
	// as on plain completions (which account/model answered, quota
	// percent for the 80-90% warning label). It is sent as one final
	// event before [DONE]; clients that ignore unknown events are
	// unaffected. C17: the same event carries the Agent Mode
	// auto-detect, so streaming /v1 clients see it too.
	meta := meguriMeta(s.Engine, res)
	meta["agent"] = agentDetectionMeta(chatReq.Messages)
	flush(map[string]any{"meguri": meta})
	fmt.Fprint(w, "data: [DONE]\n\n")
	flusher.Flush()
}

// --- /v1: Responses API (mapped onto chat) ---

type responsesRequest struct {
	Model string `json:"model"`
	Input any    `json:"input"`
	// ChatID persists both turns of this request to the chat (Gap 5).
	ChatID string `json:"chat_id"`
	// AttachmentIDs links uploaded files to this turn; requires ChatID.
	AttachmentIDs []string `json:"attachment_ids"`
}

func (s *Server) handleResponses(w http.ResponseWriter, r *http.Request) {
	var req responsesRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "invalid JSON body: "+err.Error())
		return
	}
	model := strings.TrimSpace(req.Model)
	if model == "" {
		model = "auto"
	}
	messages, err := responsesInputToMessages(req.Input)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	if len(req.AttachmentIDs) > 0 && strings.TrimSpace(req.ChatID) == "" {
		writeError(w, http.StatusBadRequest, "invalid_request", "attachment_ids requires chat_id")
		return
	}
	userContent := lastUserContent(messages)
	messages = s.withAttachmentContext(r.Context(), req.ChatID, messages, req.AttachmentIDs)
	// Shared memory, same as chat completions.
	messages = s.memoryContextFor(r.Context(), messages)
	// Token Saver (v0.3.1), same as chat completions.
	messages, _ = s.tokenSaverApply(r.Context(), messages)
	_ = s.persistUserMessage(r.Context(), req.ChatID, userContent, req.AttachmentIDs)
	res, err := s.Engine.Chat(r.Context(), model, providers.ChatRequest{Model: model, Messages: messages})
	if err != nil {
		s.persistAssistantMessage(r.Context(), req.ChatID, "error", err.Error(), "", "", model, providers.Usage{}, -1)
		s.writeRouterError(w, err)
		return
	}
	if len(res.Tries) > 0 {
		last := res.Tries[len(res.Tries)-1]
		s.persistAssistantMessage(r.Context(), req.ChatID, "assistant", res.Response.Content, res.Response.Provider, last.AccountID, res.Response.Model, res.Response.Usage, s.quotaPercentFor(res))
	} else {
		s.persistAssistantMessage(r.Context(), req.ChatID, "assistant", res.Response.Content, res.Response.Provider, "", res.Response.Model, res.Response.Usage, s.quotaPercentFor(res))
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"id":     "resp-" + newRequestID(),
		"object": "response",
		"model":  res.Response.Model,
		"status": "completed",
		"output": []any{map[string]any{
			"type": "message",
			"role": "assistant",
			"content": []any{map[string]any{
				"type": "output_text",
				"text": res.Response.Content,
			}},
		}},
		"usage": map[string]any{
			"prompt_tokens":     res.Response.Usage.PromptTokens,
			"completion_tokens": res.Response.Usage.CompletionTokens,
			"total_tokens":      res.Response.Usage.TotalTokens,
		},
		// C17: Agent Mode auto-detect, same as chat completions.
		"meguri": map[string]any{"agent": agentDetectionMeta(messages)},
	})
}

// responsesInputToMessages accepts a plain string or a list of
// {role, content} turns (content as string or content blocks).
func responsesInputToMessages(input any) ([]providers.Message, error) {
	switch v := input.(type) {
	case nil:
		return nil, fmt.Errorf("input is required")
	case string:
		if strings.TrimSpace(v) == "" {
			return nil, fmt.Errorf("input must not be empty")
		}
		return []providers.Message{{Role: "user", Content: v}}, nil
	case []any:
		var out []providers.Message
		for _, item := range v {
			m, ok := item.(map[string]any)
			if !ok {
				return nil, fmt.Errorf("input items must be objects with role and content")
			}
			role, _ := m["role"].(string)
			if role == "" {
				role = "user"
			}
			out = append(out, providers.Message{Role: role, Content: stringifyContent(m["content"])})
		}
		if len(out) == 0 {
			return nil, fmt.Errorf("input must not be empty")
		}
		return out, nil
	default:
		return nil, fmt.Errorf("input must be a string or a list of messages")
	}
}

func stringifyContent(v any) string {
	switch c := v.(type) {
	case nil:
		return ""
	case string:
		return c
	case []any:
		var parts []string
		for _, item := range c {
			if m, ok := item.(map[string]any); ok {
				if text, ok := m["text"].(string); ok {
					parts = append(parts, text)
				}
			}
		}
		return strings.Join(parts, "")
	default:
		return fmt.Sprintf("%v", v)
	}
}

// --- /v1: models ---

func (s *Server) handleModels(w http.ResponseWriter, r *http.Request) {
	// B15: dedup is per provider+model, not global model id — the
	// same model id on two providers is two different rows.
	seen := make(map[string]bool)
	data := []any{}
	for _, m := range s.Engine.Models() {
		key := m.ProviderID + "\x00" + m.Model.ID
		if seen[key] {
			continue
		}
		seen[key] = true
		data = append(data, map[string]any{
			"id":         m.Model.ID,
			"object":     "model",
			"owned_by":   m.ProviderID,
			"tier":       string(m.Tier),
			"free":       m.Model.Free,
			"free_known": m.Model.FreeKnown,
			"enabled":    m.Enabled,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"object": "list", "data": data})
}

// --- /v1: capability-gated endpoints ---
//
// The Core slice's provider backends only implement chat. Endpoints
// for the other service kinds exist so clients get an honest answer
// instead of a 404: 400 when no connected provider offers the
// capability at all, 501 when one does but the backend is not wired
// yet (a later slice adds the backend method). Image, speech, video,
// embeddings, transcriptions and fetch are wired (see media.go);
// search is still a 501: no connected provider offers a search
// backend, and Meguri does not invent one.
func (s *Server) handleUnsupported(cap providers.Capability) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		for _, a := range s.Accounts.Enabled() {
			for _, c := range a.Provider.Capabilities() {
				if c == cap {
					writeError(w, http.StatusNotImplemented, "not_implemented",
						fmt.Sprintf("capability %q is offered by %s but is not wired in the Core slice yet", cap, a.ProviderID))
					return
				}
			}
		}
		writeError(w, http.StatusBadRequest, "unsupported_capability",
			fmt.Sprintf("no connected provider offers capability %q", cap))
	}
}

// writeRouterError maps engine failures to HTTP statuses: no candidate
// is 503 (nothing can serve right now), anything else is 502 with the
// upstream detail preserved.
func (s *Server) writeRouterError(w http.ResponseWriter, err error) {
	if err == nil {
		return
	}
	if err == router.ErrNoCandidate {
		writeError(w, http.StatusServiceUnavailable, "no_candidate", err.Error())
		return
	}
	writeError(w, http.StatusBadGateway, "upstream_error", err.Error())
}

// agentDetectionMeta classifies the last user turn for Agent Mode
// (C17): /v1 and CLI clients get the same auto-detect the UI chat
// has, so a prompt like "buatkan mockup" is flagged as agent
// intent instead of being answered as plain chat. The flag is
// advisory — the caller decides whether to open an agent run —
// and suspicious prompts are not auto-activated (Detect handles
// that), exactly like the UI.
func agentDetectionMeta(msgs []providers.Message) map[string]any {
	det := agent.Detect(lastUserContent(msgs), "auto")
	return map[string]any{
		"agent": det.Agent, "kind": det.Kind, "git_host": det.GitHost,
		"auto": det.Auto, "suspicious": det.Suspicious, "reason": det.Reason,
	}
}

// warningFor returns the serving account's quota warning, if any.
func warningFor(e *router.Engine, res router.Result) string {
	if len(res.Tries) == 0 {
		return ""
	}
	return e.WarningFor(res.Tries[len(res.Tries)-1].AccountID)
}

// meguriMeta is the serving metadata attached to chat completions
// (and, as a final event, to streams): which provider and account
// answered, with which model, and the serving account's quota percent
// so the UI can render the 80-90% warning label in its own language
// instead of relying on the server's Indonesian warning string.
func meguriMeta(e *router.Engine, res router.Result) map[string]any {
	meta := map[string]any{
		"provider":       res.Response.Provider,
		"model":          res.Response.Model,
		"fallback_model": res.FallbackModel,
		"quota_warning":  warningFor(e, res),
		"tries":          len(res.Tries),
		"usage": map[string]any{
			"prompt_tokens":     res.Response.Usage.PromptTokens,
			"completion_tokens": res.Response.Usage.CompletionTokens,
			"total_tokens":      res.Response.Usage.TotalTokens,
		},
	}
	if len(res.Tries) > 0 {
		last := res.Tries[len(res.Tries)-1]
		meta["account_id"] = last.AccountID
		meta["quota_percent"] = e.Quota.Get(last.AccountID).Percent()
	}
	return meta
}

func newRequestID() string {
	return fmt.Sprintf("%d", time.Now().UnixNano())
}

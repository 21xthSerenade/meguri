// Package server is Meguri's HTTP layer: the OpenAI-compatible API that
// clients talk to, and the dashboard API the UI calls.
//
// It owns no routing or provider logic — it translates HTTP into router
// calls and router results back into HTTP.
package server

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/21xthSerenade/meguri/internal/config"
	"github.com/21xthSerenade/meguri/internal/oauth"
	"github.com/21xthSerenade/meguri/internal/provider"
	"github.com/21xthSerenade/meguri/internal/router"
	"github.com/21xthSerenade/meguri/internal/store"
)

// Server serves the API and the dashboard.
type Server struct {
	rt      atomic.Pointer[router.Router]
	st      *store.Store
	cfgMu   sync.Mutex
	cfg     *config.Config
	cfgPath string
	// reload rebuilds providers + router from a new config and swaps them in.
	reload func(*config.Config) error
	uiFS   fs.FS
	// oauth is the Connections token store (nil until SetOAuth).
	oauthMu     sync.Mutex
	oauthStore  *oauth.Store
	oauthReload func() error
	// pending holds logins waiting for their callback, keyed by state.
	pending map[string]pendingLogin
	// tokenURLs overrides the OAuth token endpoint per provider, and
	// userinfoURL overrides the Google userinfo endpoint — tests point
	// them at local mock servers so no test ever touches the real
	// provider. Empty in production.
	tokenURLs   map[string]string
	userinfoURL string
}

// New builds a Server. reload is called after the dashboard changes keys;
// it must rebuild the router from cfg and call SetRouter/SetConfig.
func New(rt *router.Router, st *store.Store, cfg *config.Config, cfgPath string, reload func(*config.Config) error, uiFS fs.FS) *Server {
	s := &Server{st: st, cfg: cfg, cfgPath: cfgPath, reload: reload, uiFS: uiFS}
	s.rt.Store(rt)
	return s
}

// SetRouter swaps the active router (used after a config reload).
func (s *Server) SetRouter(rt *router.Router) { s.rt.Store(rt) }

// SetConfig swaps the active config (used after a config reload).
func (s *Server) SetConfig(cfg *config.Config) {
	s.cfgMu.Lock()
	defer s.cfgMu.Unlock()
	s.cfg = cfg
}

// Handler returns the full route table.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/chat/completions", s.handleChat)
	mux.HandleFunc("GET /v1/models", s.handleModels)
	mux.HandleFunc("GET /api/providers", s.handleProviders)
	mux.HandleFunc("GET /api/usage", s.handleUsage)
	mux.HandleFunc("GET /api/model-usage", s.handleModelUsage)
	mux.HandleFunc("GET /api/logs", s.handleLogs)
	mux.HandleFunc("GET /api/config", s.handleConfig)
	mux.HandleFunc("POST /api/keys", s.handleAddKey)
	mux.HandleFunc("DELETE /api/keys", s.handleRemoveKey)
	mux.HandleFunc("POST /api/oauth/start", s.handleOAuthStart)
	mux.HandleFunc("GET /callback", s.handleCallback)
	mux.HandleFunc("POST /api/oauth/exchange", s.handleOAuthExchange)
	mux.HandleFunc("POST /api/oauth/disconnect", s.handleOAuthDisconnect)
	mux.HandleFunc("GET /api/oauth", s.handleOAuthList)
	mux.HandleFunc("POST /api/oauth/round-robin", s.handleOAuthRoundRobin)
	mux.HandleFunc("POST /api/oauth/models", s.handleOAuthModels)
	mux.Handle("/", http.FileServer(http.FS(s.uiFS)))
	return mux
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, code, msg string) {
	writeJSON(w, status, map[string]any{
		"error": map[string]string{"message": msg, "type": "meguri_error", "code": code},
	})
}

// --- OpenAI-compatible API ---

type chatRequestBody struct {
	Model       string             `json:"model"`
	Messages    []provider.Message `json:"messages"`
	Temperature *float64           `json:"temperature"`
	MaxTokens   *int               `json:"max_tokens"`
	Stream      bool               `json:"stream"`
}

func (s *Server) handleModels(w http.ResponseWriter, r *http.Request) {
	models := s.rt.Load().Models()
	data := make([]map[string]any, 0, len(models))
	for _, m := range models {
		data = append(data, map[string]any{
			"id": m.ID, "object": "model", "owned_by": m.Provider,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"object": "list", "data": data})
}

func (s *Server) handleChat(w http.ResponseWriter, r *http.Request) {
	var body chatRequestBody
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "invalid JSON body: "+err.Error())
		return
	}
	if strings.TrimSpace(body.Model) == "" {
		writeError(w, http.StatusBadRequest, "invalid_request", "model is required")
		return
	}
	if len(body.Messages) == 0 {
		writeError(w, http.StatusBadRequest, "invalid_request", "at least one message is required")
		return
	}
	req := provider.ChatRequest{
		Model:       body.Model,
		Messages:    body.Messages,
		Temperature: body.Temperature,
		MaxTokens:   body.MaxTokens,
		Stream:      body.Stream,
	}
	if body.Stream {
		s.handleChatStream(w, r, req)
		return
	}
	resp, err := s.rt.Load().Chat(r.Context(), body.Model, req)
	if err != nil {
		s.writeUpstreamError(w, err)
		return
	}
	s.st.AddTokens(resp.Provider, resp.Model, resp.Usage)
	writeJSON(w, http.StatusOK, map[string]any{
		"id":      newCompletionID(),
		"object":  "chat.completion",
		"created": time.Now().Unix(),
		"model":   resp.Model,
		"choices": []map[string]any{{
			"index": 0,
			"message": map[string]string{
				"role": "assistant", "content": resp.Content,
			},
			"finish_reason": "stop",
		}},
		"usage": map[string]int{
			"prompt_tokens":     resp.Usage.PromptTokens,
			"completion_tokens": resp.Usage.CompletionTokens,
			"total_tokens":      resp.Usage.TotalTokens,
		},
	})
}

func (s *Server) handleChatStream(w http.ResponseWriter, r *http.Request, req provider.ChatRequest) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, http.StatusInternalServerError, "stream_unsupported", "streaming is not supported by this server")
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")

	id := newCompletionID()
	created := time.Now().Unix()
	written := false
	// streamModel is the concrete model serving this stream (aliases are
	// resolved by the router); it starts as the requested name and is
	// corrected by the first chunk that carries one.
	streamModel := req.Model
	writeChunk := func(content string, done bool, usage *provider.Usage) {
		chunk := map[string]any{
			"id": id, "object": "chat.completion.chunk", "created": created,
			"model": streamModel,
			"choices": []map[string]any{{
				"index":         0,
				"delta":         map[string]string{"content": content},
				"finish_reason": nil,
			}},
		}
		if done {
			chunk["choices"] = []map[string]any{{
				"index": 0, "delta": map[string]string{},
				"finish_reason": "stop",
			}}
		}
		if usage != nil {
			chunk["usage"] = map[string]int{
				"prompt_tokens":     usage.PromptTokens,
				"completion_tokens": usage.CompletionTokens,
				"total_tokens":      usage.TotalTokens,
			}
		}
		raw, _ := json.Marshal(chunk)
		fmt.Fprintf(w, "data: %s\n\n", raw)
		flusher.Flush()
		written = true
	}

	var lastUsage *provider.Usage
	servedBy, err := s.rt.Load().ChatStream(r.Context(), req.Model, req, func(chunk provider.StreamChunk) error {
		if chunk.Model != "" {
			streamModel = chunk.Model
		}
		if chunk.Usage != nil {
			lastUsage = chunk.Usage
		}
		if chunk.Done {
			writeChunk("", true, lastUsage)
			return nil
		}
		if chunk.Content != "" {
			writeChunk(chunk.Content, false, nil)
		}
		return nil
	})
	if err != nil {
		if !written {
			// Nothing was sent yet: failover already ran, so report the
			// upstream failure as a normal JSON error.
			s.writeUpstreamError(w, err)
			return
		}
		// Mid-stream failure: the client already got chunks; just end.
		fmt.Fprint(w, "data: [DONE]\n\n")
		flusher.Flush()
		return
	}
	if lastUsage != nil {
		s.st.AddTokens(servedBy, streamModel, *lastUsage)
	}
	fmt.Fprint(w, "data: [DONE]\n\n")
	flusher.Flush()
}

func (s *Server) writeUpstreamError(w http.ResponseWriter, err error) {
	if errors.Is(err, router.ErrUnknownModel) {
		writeError(w, http.StatusNotFound, "model_not_found", err.Error())
		return
	}
	writeError(w, http.StatusBadGateway, "upstream_error", err.Error())
}

func newCompletionID() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return "chatcmpl-meguri-" + hex.EncodeToString(b[:])
}

// --- Dashboard API ---

type keyPreview struct {
	Index   int    `json:"index"`
	Preview string `json:"preview"`
}

func previewKey(key string) string {
	if len(key) <= 8 {
		return "••••••••"
	}
	return key[:4] + "…" + key[len(key)-4:]
}

func (s *Server) handleProviders(w http.ResponseWriter, r *http.Request) {
	s.cfgMu.Lock()
	defer s.cfgMu.Unlock()
	out := make([]map[string]any, 0, len(s.cfg.Providers))
	for _, p := range s.cfg.Providers {
		previews := make([]keyPreview, 0, len(p.Keys))
		placeholder := false
		for i, k := range p.Keys {
			previews = append(previews, keyPreview{Index: i, Preview: previewKey(k)})
			if isPlaceholderKey(k) {
				placeholder = true
			}
		}
		status, discErr := s.providerStatus(p)
		entry := map[string]any{
			"name": p.Name, "type": p.Type, "kind": p.Kind, "models": p.Models,
			"keys": len(p.Keys), "key_previews": previews,
			"status": status, "placeholder_keys": placeholder,
		}
		if discErr != "" {
			entry["discovery_error"] = discErr
		}
		if store, _ := s.oauth(); store != nil {
			entry["connections"] = store.PublicConnections(p.Name)
			entry["round_robin"] = store.RoundRobin(p.Name)
			entry["disabled_models"] = store.Disabled(p.Name)
		}
		out = append(out, entry)
	}
	writeJSON(w, http.StatusOK, out)
}

// parseRange reads the ?range= query parameter shared by /api/usage
// and /api/model-usage: "today" (default), "7d" or "30d".
func parseRange(r *http.Request) (string, bool) {
	rng := r.URL.Query().Get("range")
	if rng == "" {
		return "today", true
	}
	switch rng {
	case "today", "7d", "30d":
		return rng, true
	}
	return "", false
}

func (s *Server) handleUsage(w http.ResponseWriter, r *http.Request) {
	rng, ok := parseRange(r)
	if !ok {
		writeError(w, http.StatusBadRequest, "invalid_request", "range must be today, 7d or 30d")
		return
	}
	writeJSON(w, http.StatusOK, s.st.UsageRange(rng))
}

func (s *Server) handleLogs(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.st.Log())
}

func (s *Server) handleConfig(w http.ResponseWriter, r *http.Request) {
	s.cfgMu.Lock()
	defer s.cfgMu.Unlock()
	writeJSON(w, http.StatusOK, map[string]any{
		"listen":  s.cfg.Listen,
		"order":   s.cfg.Router.Order,
		"aliases": s.cfg.Router.Aliases,
	})
}

type keyRequest struct {
	Provider string `json:"provider"`
	Key      string `json:"key"`
	Index    *int   `json:"index"`
}

// mutateConfig loads the config from disk, applies fn, saves it, reloads
// the router and swaps the in-memory config. The file on disk is the
// source of truth.
//
// The lock is released before calling reload: reload swaps the config
// through SetConfig, which takes the same mutex, so holding it across
// the call would deadlock the server (and with it /api/providers and
// /api/config) on the first key add or remove.
func (s *Server) mutateConfig(fn func(*config.Config) error) error {
	s.cfgMu.Lock()
	cfg, err := config.Load(s.cfgPath)
	if err != nil {
		s.cfgMu.Unlock()
		return fmt.Errorf("reload config: %w", err)
	}
	if err := fn(cfg); err != nil {
		s.cfgMu.Unlock()
		return err
	}
	if err := cfg.Save(s.cfgPath); err != nil {
		s.cfgMu.Unlock()
		return err
	}
	s.cfgMu.Unlock()
	if err := s.reload(cfg); err != nil {
		return fmt.Errorf("apply new config: %w", err)
	}
	s.cfgMu.Lock()
	s.cfg = cfg
	s.cfgMu.Unlock()
	return nil
}

func (s *Server) handleAddKey(w http.ResponseWriter, r *http.Request) {
	var body keyRequest
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "invalid JSON body")
		return
	}
	if strings.TrimSpace(body.Provider) == "" || strings.TrimSpace(body.Key) == "" {
		writeError(w, http.StatusBadRequest, "invalid_request", "provider and key are required")
		return
	}
	err := s.mutateConfig(func(cfg *config.Config) error {
		p := cfg.ProviderByName(body.Provider)
		if p == nil {
			return fmt.Errorf("unknown provider %q", body.Provider)
		}
		for _, k := range p.Keys {
			if k == body.Key {
				return fmt.Errorf("key already exists for provider %q", body.Provider)
			}
		}
		p.Keys = append(p.Keys, body.Key)
		return nil
	})
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleRemoveKey(w http.ResponseWriter, r *http.Request) {
	var body keyRequest
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "invalid JSON body")
		return
	}
	if strings.TrimSpace(body.Provider) == "" || body.Index == nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "provider and index are required")
		return
	}
	err := s.mutateConfig(func(cfg *config.Config) error {
		p := cfg.ProviderByName(body.Provider)
		if p == nil {
			return fmt.Errorf("unknown provider %q", body.Provider)
		}
		if *body.Index < 0 || *body.Index >= len(p.Keys) {
			return fmt.Errorf("key index %d out of range for provider %q", *body.Index, body.Provider)
		}
		// Removing the last key is allowed: the provider becomes
		// dormant (no keys) until a key is added again (v0.2.1).
		p.Keys = append(p.Keys[:*body.Index], p.Keys[*body.Index+1:]...)
		return nil
	})
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// Chat persistence + model comparison + attachments API
// (/api/v3/chats/*, /api/v3/compare) for the v0.3.0 Gap 5 slice.
//
// The server is the source of truth for chat history: the UI loads
// the chat list and messages from here, and /v1 chat completions
// persist both turns when the request carries a chat_id. Incognito
// chats never reach this API (the service refuses them); the UI
// keeps them in memory only.
package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"

	"github.com/21xthSerenade/meguri/internal/chat"
	"github.com/21xthSerenade/meguri/internal/db"
	"github.com/21xthSerenade/meguri/internal/observability"
	"github.com/21xthSerenade/meguri/internal/providers"
	"github.com/21xthSerenade/meguri/internal/router"
)

// SetChat wires the chat service after construction. Nil means chat
// persistence is not wired: the /api/v3/chats/* and /api/v3/compare
// endpoints answer 503 and /v1 chat works exactly as before.
func (s *Server) SetChat(svc *chat.Service) { s.Chat = svc }

// requireChat writes a 503 when the chat service is not wired.
func (s *Server) requireChat(w http.ResponseWriter) *chat.Service {
	svc := s.Chat
	if svc == nil {
		writeError(w, http.StatusServiceUnavailable, "chat_unavailable",
			"chat service is not configured on this server")
		return nil
	}
	return svc
}

func chatToJSON(c db.Chat) map[string]any {
	return map[string]any{
		"id": c.ID, "title": c.Title, "folder": c.Folder, "model": c.Model,
		"agent_mode": c.AgentMode, "system_prompt": c.SystemPrompt,
		"template_name": c.TemplateName, "incognito": c.Incognito,
		"created_at": c.CreatedAt.Format("2006-01-02T15:04:05Z"),
		"updated_at": c.UpdatedAt.Format("2006-01-02T15:04:05Z"),
	}
}

func chatMessageToJSON(m db.ChatMessage) map[string]any {
	atts := m.Attachments
	if atts == nil {
		atts = []string{}
	}
	// A5: usage + quota percent persist on the message, so the
	// quota warning and token counts survive a reload. quota_percent
	// -1 means unknown (no limit reported).
	return map[string]any{
		"id": m.ID, "chat_id": m.ChatID, "role": m.Role, "content": m.Content,
		"provider": m.Provider, "account_id": m.AccountID, "model": m.Model,
		"attachments": atts, "pinned": m.Pinned,
		"usage": map[string]any{
			"prompt_tokens": m.PromptTokens, "completion_tokens": m.CompletionTokens,
			"total_tokens": m.TotalTokens,
		},
		"quota_percent": m.QuotaPercent,
		"created_at":    m.CreatedAt.Format("2006-01-02T15:04:05Z"),
	}
}

func attachmentToJSON(a db.Attachment) map[string]any {
	return map[string]any{
		"id": a.ID, "chat_id": a.ChatID, "message_id": a.MessageID,
		"filename": a.Filename, "mime": a.MIME, "size": a.Size,
		"text_extract": a.TextExtract,
		"created_at":   a.CreatedAt.Format("2006-01-02T15:04:05Z"),
	}
}

// expandMessageAttachments renders a message with its attachments
// expanded to {id, filename, mime, size} objects, so a reloaded
// chat can show what was attached. An attachment whose row or file
// is gone is NEVER dropped silently (C25): it is rendered with
// not_transferred=true and a clear note, so the user sees "file not
// transferred" instead of wondering where their file went.
func (s *Server) expandMessageAttachments(ctx context.Context, m db.ChatMessage) map[string]any {
	out := chatMessageToJSON(m)
	if len(m.Attachments) == 0 {
		return out
	}
	expanded := []any{}
	for _, id := range m.Attachments {
		att, err := s.Chat.GetAttachment(ctx, id)
		if err != nil {
			expanded = append(expanded, map[string]any{
				"id": id, "not_transferred": true,
				"note": "file not transferred — this attachment did not travel in the backup/sync, or was deleted",
			})
			continue
		}
		if _, err := os.Stat(att.Path); err != nil {
			expanded = append(expanded, map[string]any{
				"id": att.ID, "filename": att.Filename, "mime": att.MIME, "size": att.Size,
				"not_transferred": true,
				"note":            "file not transferred — the file is missing on this device",
			})
			continue
		}
		expanded = append(expanded, map[string]any{
			"id": att.ID, "filename": att.Filename, "mime": att.MIME, "size": att.Size,
		})
	}
	out["attachments"] = expanded
	return out
}

// writeChatNotFound maps a missing chat/message/attachment to 404;
// anything else is a 500. Returns true when it wrote a response.
func writeChatNotFound(w http.ResponseWriter, err error) bool {
	if errors.Is(err, sql.ErrNoRows) {
		writeError(w, http.StatusNotFound, "not_found", "chat not found")
		return true
	}
	return false
}

// notifyAuthChange marks the device dirty for the debounced
// auto-backup (C24): chats/messages/attachments changed locally.
// No-op when auth is not wired.
func (s *Server) notifyAuthChange() {
	if s.Auth != nil {
		s.Auth.NotifyChange()
	}
}

// maybeCleanupUnlinked runs the throttled 24h unlinked-attachment
// cleanup (C32) on the way through chat requests: first request
// after (re)start, then at most hourly. No-op when chat is not wired.
func (s *Server) maybeCleanupUnlinked(ctx context.Context) {
	if s.Chat != nil {
		_ = s.Chat.MaybeCleanupUnlinked(ctx)
	}
}

// --- GET /api/v3/chats ---

func (s *Server) handleChatsList(w http.ResponseWriter, r *http.Request) {
	svc := s.requireChat(w)
	if svc == nil {
		return
	}
	s.maybeCleanupUnlinked(r.Context())
	chats, err := svc.ListChats(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	out := []any{}
	for _, c := range chats {
		out = append(out, chatToJSON(c))
	}
	writeJSON(w, http.StatusOK, map[string]any{"chats": out})
}

// --- POST /api/v3/chats ---

type createChatRequest struct {
	ID           string `json:"id"`
	Title        string `json:"title"`
	Folder       string `json:"folder"`
	Model        string `json:"model"`
	AgentMode    string `json:"agent_mode"`
	SystemPrompt string `json:"system_prompt"`
	TemplateName string `json:"template_name"`
	Incognito    bool   `json:"incognito"`
}

func (s *Server) handleChatsCreate(w http.ResponseWriter, r *http.Request) {
	svc := s.requireChat(w)
	if svc == nil {
		return
	}
	var req createChatRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "invalid JSON body: "+err.Error())
		return
	}
	if req.Incognito {
		writeError(w, http.StatusBadRequest, "invalid_request", "incognito chats are never persisted")
		return
	}
	if req.AgentMode != "" && req.AgentMode != "auto" && req.AgentMode != "on" && req.AgentMode != "off" {
		writeError(w, http.StatusBadRequest, "invalid_request", "agent_mode must be auto, on or off")
		return
	}
	c, err := svc.CreateChat(r.Context(), db.Chat{
		ID: req.ID, Title: req.Title, Folder: req.Folder,
		Model: req.Model, AgentMode: req.AgentMode,
		SystemPrompt: req.SystemPrompt, TemplateName: req.TemplateName,
		Incognito: false,
	})
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	s.notifyAuthChange()
	writeJSON(w, http.StatusCreated, chatToJSON(c))
}

// --- GET /api/v3/chats/{id} ---

func (s *Server) handleChatGet(w http.ResponseWriter, r *http.Request) {
	svc := s.requireChat(w)
	if svc == nil {
		return
	}
	c, err := svc.GetChat(r.Context(), r.PathValue("id"))
	if err != nil {
		if writeChatNotFound(w, err) {
			return
		}
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, chatToJSON(c))
}

// --- PATCH /api/v3/chats/{id} ---

func (s *Server) handleChatPatch(w http.ResponseWriter, r *http.Request) {
	svc := s.requireChat(w)
	if svc == nil {
		return
	}
	id := r.PathValue("id")
	c, err := svc.GetChat(r.Context(), id)
	if err != nil {
		if writeChatNotFound(w, err) {
			return
		}
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	var patch map[string]any
	if err := json.NewDecoder(r.Body).Decode(&patch); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "invalid JSON body: "+err.Error())
		return
	}
	if v, ok := patch["title"].(string); ok {
		c.Title = v
	}
	if v, ok := patch["folder"].(string); ok {
		c.Folder = v
	}
	if v, ok := patch["model"].(string); ok {
		c.Model = v
	}
	if v, ok := patch["system_prompt"].(string); ok {
		c.SystemPrompt = v
	}
	if v, ok := patch["template_name"].(string); ok {
		c.TemplateName = v
	}
	if v, ok := patch["agent_mode"].(string); ok {
		if v != "auto" && v != "on" && v != "off" {
			writeError(w, http.StatusBadRequest, "invalid_request", "agent_mode must be auto, on or off")
			return
		}
		c.AgentMode = v
	}
	if err := svc.UpdateChat(r.Context(), c); err != nil {
		if writeChatNotFound(w, err) {
			return
		}
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	s.notifyAuthChange()
	writeJSON(w, http.StatusOK, chatToJSON(c))
}

// --- DELETE /api/v3/chats/{id} ---

func (s *Server) handleChatDelete(w http.ResponseWriter, r *http.Request) {
	svc := s.requireChat(w)
	if svc == nil {
		return
	}
	if err := svc.DeleteChat(r.Context(), r.PathValue("id")); err != nil {
		if writeChatNotFound(w, err) {
			return
		}
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	s.notifyAuthChange()
	writeJSON(w, http.StatusOK, map[string]any{"deleted": true})
}

// --- GET /api/v3/chats/{id}/messages ---

func (s *Server) handleChatMessagesList(w http.ResponseWriter, r *http.Request) {
	svc := s.requireChat(w)
	if svc == nil {
		return
	}
	id := r.PathValue("id")
	if _, err := svc.GetChat(r.Context(), id); err != nil {
		if writeChatNotFound(w, err) {
			return
		}
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	msgs, err := svc.ListMessages(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	out := []any{}
	for _, m := range msgs {
		out = append(out, s.expandMessageAttachments(r.Context(), m))
	}
	writeJSON(w, http.StatusOK, map[string]any{"messages": out})
}

// --- POST /api/v3/chats/{id}/messages ---

type createChatMessageRequest struct {
	ID          string   `json:"id"`
	Role        string   `json:"role"`
	Content     string   `json:"content"`
	Provider    string   `json:"provider"`
	AccountID   string   `json:"account_id"`
	Model       string   `json:"model"`
	Attachments []string `json:"attachments"`
}

var validMessageRoles = map[string]bool{
	"user": true, "assistant": true, "agent": true, "error": true, "system": true,
}

func (s *Server) handleChatMessagesCreate(w http.ResponseWriter, r *http.Request) {
	svc := s.requireChat(w)
	if svc == nil {
		return
	}
	id := r.PathValue("id")
	var req createChatMessageRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "invalid JSON body: "+err.Error())
		return
	}
	if !validMessageRoles[req.Role] {
		writeError(w, http.StatusBadRequest, "invalid_request", "role must be user, assistant, agent, error or system")
		return
	}
	m, err := svc.AddMessage(r.Context(), db.ChatMessage{
		ID: req.ID, ChatID: id, Role: req.Role, Content: req.Content,
		Provider: req.Provider, AccountID: req.AccountID, Model: req.Model,
		Attachments: req.Attachments,
	})
	if err != nil {
		if writeChatNotFound(w, err) {
			return
		}
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	s.notifyAuthChange()
	writeJSON(w, http.StatusCreated, chatMessageToJSON(m))
}

// --- PATCH /api/v3/chats/{id}/messages/{message_id} ---
//
// Only the pinned flag is mutable through the API (pin/unpin in the
// chat view). The path carries the message id; the body carries
// {"pinned": true|false}.

func (s *Server) handleChatMessagePatch(w http.ResponseWriter, r *http.Request) {
	svc := s.requireChat(w)
	if svc == nil {
		return
	}
	chatID := r.PathValue("id")
	msgID := r.PathValue("message_id")
	m, err := svc.DB.GetMessage(r.Context(), msgID)
	if err != nil {
		if writeChatNotFound(w, err) {
			return
		}
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	if m.ChatID != chatID {
		writeError(w, http.StatusNotFound, "not_found", "message not found in this chat")
		return
	}
	var patch struct {
		Pinned *bool `json:"pinned"`
	}
	if err := json.NewDecoder(r.Body).Decode(&patch); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "invalid JSON body: "+err.Error())
		return
	}
	if patch.Pinned == nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "pinned is required")
		return
	}
	if err := svc.SetMessagePinned(r.Context(), msgID, *patch.Pinned); err != nil {
		if writeChatNotFound(w, err) {
			return
		}
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	m.Pinned = *patch.Pinned
	writeJSON(w, http.StatusOK, chatMessageToJSON(m))
}

// --- POST /api/v3/chats/{id}/attachments ---
//
// Multipart upload, one "file" field, 10 MB cap. The file is stored
// under <data>/attachments/<chat-id>/ and its extracted text is
// recorded, so the send path never re-reads the disk for text.

func (s *Server) handleChatAttachmentUpload(w http.ResponseWriter, r *http.Request) {
	svc := s.requireChat(w)
	if svc == nil {
		return
	}
	s.maybeCleanupUnlinked(r.Context())
	chatID := r.PathValue("id")
	if _, err := svc.GetChat(r.Context(), chatID); err != nil {
		if writeChatNotFound(w, err) {
			return
		}
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	// 1 MB of slack past the cap so an over-cap file is detected by
	// the service (413) instead of failing the multipart parse.
	if err := r.ParseMultipartForm(chat.MaxAttachmentBytes + (1 << 20)); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "invalid multipart body: "+err.Error())
		return
	}
	file, header, err := r.FormFile("file")
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "a file field named \"file\" is required")
		return
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, chat.MaxAttachmentBytes+1))
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "read upload: "+err.Error())
		return
	}
	att, err := svc.UploadAttachment(r.Context(), chatID, header.Filename, header.Header.Get("Content-Type"), data)
	if err != nil {
		switch {
		case errors.Is(err, chat.ErrTooLarge):
			writeError(w, http.StatusRequestEntityTooLarge, "file_too_large", err.Error())
		case errors.Is(err, chat.ErrUnsupportedType):
			writeError(w, http.StatusBadRequest, "unsupported_file_type", err.Error())
		case writeChatNotFound(w, err):
		default:
			writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		}
		return
	}
	s.notifyAuthChange()
	writeJSON(w, http.StatusCreated, attachmentToJSON(att))
}

// --- DELETE /api/v3/attachments/{id} (C33) ---
//
// Removes one attachment: its row, its file on disk, and its id
// from any message that referenced it. The message itself stays.
func (s *Server) handleAttachmentDelete(w http.ResponseWriter, r *http.Request) {
	svc := s.requireChat(w)
	if svc == nil {
		return
	}
	att, err := svc.DeleteAttachment(r.Context(), r.PathValue("id"))
	if err != nil {
		if writeChatNotFound(w, err) {
			return
		}
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	s.notifyAuthChange()
	writeJSON(w, http.StatusOK, map[string]any{"deleted": true, "id": att.ID, "filename": att.Filename})
}

// --- POST /api/v3/compare ---
//
// One prompt, 2-3 models, answers side by side. A failing model
// reports its error in its own column, never fails the comparison.

type compareRequest struct {
	Prompt      string   `json:"prompt"`
	Models      []string `json:"models"`
	ChatID      string   `json:"chat_id"`
	Temperature *float64 `json:"temperature"`
	MaxTokens   *int     `json:"max_tokens"`
}

func (s *Server) handleCompare(w http.ResponseWriter, r *http.Request) {
	svc := s.requireChat(w)
	if svc == nil {
		return
	}
	var req compareRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "invalid JSON body: "+err.Error())
		return
	}
	if strings.TrimSpace(req.Prompt) == "" {
		writeError(w, http.StatusBadRequest, "invalid_request", "prompt must not be empty")
		return
	}
	if len(req.Models) < 2 || len(req.Models) > 3 {
		writeError(w, http.StatusBadRequest, "invalid_request", "models must list 2 or 3 model ids")
		return
	}
	seen := map[string]bool{}
	for _, m := range req.Models {
		m = strings.TrimSpace(m)
		if m == "" {
			writeError(w, http.StatusBadRequest, "invalid_request", "model ids must not be empty")
			return
		}
		if seen[m] {
			writeError(w, http.StatusBadRequest, "invalid_request", "models must be distinct")
			return
		}
		seen[m] = true
		// Aliases (auto/fast/smart) expand to several providers, so
		// they cannot be a compare column.
		if _, isAlias := s.Engine.Selector.Aliases[m]; isAlias {
			writeError(w, http.StatusBadRequest, "invalid_request", fmt.Sprintf("model %q is an alias, not a model id", m))
			return
		}
	}
	if req.ChatID != "" {
		if _, err := svc.GetChat(r.Context(), req.ChatID); err != nil {
			if writeChatNotFound(w, err) {
				return
			}
			writeError(w, http.StatusInternalServerError, "internal", err.Error())
			return
		}
	}
	results := s.Engine.Compare(r.Context(), req.Models, providers.ChatRequest{
		Model: "",
		// Shared memory, same as /v1 chat (C29): every compared
		// model sees the same retrieved facts, so the comparison
		// is over answers grounded in the same memory.
		Messages:    s.memoryContextFor(r.Context(), []providers.Message{{Role: "user", Content: req.Prompt}}),
		Temperature: req.Temperature,
		MaxTokens:   req.MaxTokens,
	})
	out := []any{}
	for _, res := range results {
		item := map[string]any{
			"model": res.Model, "provider": res.Provider, "account_id": res.AccountID,
			"content": res.Content, "latency_ms": res.LatencyMs,
			"usage": map[string]any{
				"prompt_tokens":     res.Usage.PromptTokens,
				"completion_tokens": res.Usage.CompletionTokens,
				"total_tokens":      res.Usage.TotalTokens,
			},
		}
		if res.Error != "" {
			item["error"] = res.Error
		}
		out = append(out, item)
	}
	writeJSON(w, http.StatusOK, map[string]any{"results": out})
}

// --- /v1 persistence helpers ---
//
// When a /v1 chat request carries a chat_id, both turns are persisted
// (best effort: a persistence failure is logged, never fails the
// chat response). The stored user message keeps the original text +
// attachment ids; the upstream request carries the augmented text +
// image parts.

// persistUserMessage saves the user turn and returns its id ("" when
// persistence is off or failed).
func (s *Server) persistUserMessage(ctx context.Context, chatID, content string, attachmentIDs []string) string {
	if s.Chat == nil || strings.TrimSpace(chatID) == "" {
		return ""
	}
	m, err := s.Chat.AddMessage(ctx, db.ChatMessage{
		ChatID: chatID, Role: "user", Content: content, Attachments: attachmentIDs,
	})
	if err != nil {
		s.Logger.Warn("persist user message failed", observability.F("err", err))
		return ""
	}
	return m.ID
}

// persistAssistantMessage saves the assistant (or error) turn,
// including the real token usage and quota percent at serve time
// (A5), so the warning and counts survive a reload.
func (s *Server) persistAssistantMessage(ctx context.Context, chatID, role, content, provider, accountID, model string, usage providers.Usage, quotaPercent float64) {
	if s.Chat == nil || strings.TrimSpace(chatID) == "" {
		return
	}
	if _, err := s.Chat.AddMessage(ctx, db.ChatMessage{
		ChatID: chatID, Role: role, Content: content,
		Provider: provider, AccountID: accountID, Model: model,
		PromptTokens: usage.PromptTokens, CompletionTokens: usage.CompletionTokens,
		TotalTokens: usage.TotalTokens, QuotaPercent: quotaPercent,
	}); err != nil {
		s.Logger.Warn("persist assistant message failed", observability.F("err", err))
	}
}

// quotaPercentFor returns the serving account's quota percent for a
// router result (-1 when no account served or no limit is known).
func (s *Server) quotaPercentFor(res router.Result) float64 {
	if s.Engine == nil || s.Engine.Quota == nil || len(res.Tries) == 0 {
		return -1
	}
	return s.Engine.Quota.Get(res.Tries[len(res.Tries)-1].AccountID).Percent()
}

// withAttachmentContext augments the last user turn of msgs with the
// attachments' text context and image parts. It returns the messages
// to send upstream; the stored message is untouched.
func (s *Server) withAttachmentContext(ctx context.Context, chatID string, msgs []providers.Message, attachmentIDs []string) []providers.Message {
	if s.Chat == nil || len(attachmentIDs) == 0 || len(msgs) == 0 {
		return msgs
	}
	textCtx, images, err := s.Chat.AttachmentContext(ctx, chatID, attachmentIDs)
	if err != nil {
		s.Logger.Warn("attachment context failed", observability.F("err", err))
		return msgs
	}
	if textCtx == "" && len(images) == 0 {
		return msgs
	}
	out := append([]providers.Message(nil), msgs...)
	last := len(out) - 1
	// Attachments belong to the last user turn; if the last turn is
	// not a user turn (should not happen from the UI), leave the
	// messages alone rather than attaching files to the wrong turn.
	if out[last].Role != "user" {
		return msgs
	}
	content := out[last].Content
	if textCtx != "" {
		content = content + "\n\n" + textCtx
	}
	parts := []providers.ContentPart{{Type: "text", Text: content}}
	parts = append(parts, images...)
	out[last] = providers.Message{Role: "user", Content: content, Parts: parts}
	return out
}

// lastUserContent returns the last user turn's text, for persistence.
func lastUserContent(msgs []providers.Message) string {
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Role == "user" {
			return msgs[i].Content
		}
	}
	return ""
}

// Agent Mode dashboard API (/api/v3/agent/*) for the v0.3.0 Agent
// Mode slice.
//
// Flow (Plan-and-Execute, permission-gated): detect intent ->
// create run (plan, awaiting_permission) -> permission (execute)
// -> execute over SSE (model draft streams, files are written,
// verification runs) -> a second permission (push) gates any
// push/merge/publish step. Git integrations live here too:
// Settings > Integrasi connects once, Agent Mode reuses it, and the
// token is encrypted at rest and never returned by any endpoint.
//
// The model draft runs through the normal router (Engine.ChatStream)
// with shared-memory context injected exactly like /v1 chat, so
// Agent Mode sees the same memory and the same SSE streaming.
package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"

	"github.com/21xthSerenade/meguri/internal/agent"
	"github.com/21xthSerenade/meguri/internal/providers"
)

// SetAgent wires the Agent Mode service after construction. The
// model adapter (Engine.ChatStream + memory injection) is installed
// only when the service has no ChatStream yet, so tests can pass a
// fake draft function.
func (s *Server) SetAgent(svc *agent.Service) {
	s.Agent = svc
	if svc != nil && svc.ChatStream == nil {
		svc.ChatStream = s.agentChatStream
	}
}

func (s *Server) requireAgent(w http.ResponseWriter) *agent.Service {
	if s.Agent == nil {
		writeError(w, http.StatusServiceUnavailable, "agent_unavailable",
			"agent service is not configured on this server")
		return nil
	}
	return s.Agent
}

// agentChatStream adapts Engine.ChatStream to the agent's model
// function, with shared-memory context injected like /v1 chat.
func (s *Server) agentChatStream(ctx context.Context, model string, messages []providers.Message, onText func(string) error) error {
	messages = s.memoryContextFor(ctx, messages)
	_, err := s.Engine.ChatStream(ctx, model, providers.ChatRequest{
		Model: model, Messages: messages, Stream: true,
	}, func(c providers.StreamChunk) error {
		if c.Content == "" {
			return nil
		}
		return onText(c.Content)
	})
	return err
}

func runToJSON(r *agent.Run) map[string]any {
	steps := make([]any, 0, len(r.Steps))
	for _, st := range r.Steps {
		steps = append(steps, map[string]any{
			"title": st.Title, "title_key": st.TitleKey, "detail": st.Detail, "kind": st.Kind,
			"needs_permission": st.NeedsPermission, "irreversible": st.Irreversible,
			"status": st.Status, "note": st.Note,
		})
	}
	planSteps := make([]any, 0, len(r.Plan.Steps))
	for _, st := range r.Plan.Steps {
		planSteps = append(planSteps, map[string]any{
			"title": st.Title, "title_key": st.TitleKey, "detail": st.Detail, "kind": st.Kind,
			"needs_permission": st.NeedsPermission, "irreversible": st.Irreversible,
		})
	}
	files := make([]any, 0, len(r.Files))
	for _, f := range r.Files {
		files = append(files, map[string]any{"path": f.Path, "size": f.Size})
	}
	return map[string]any{
		"id": r.ID, "chat_id": r.ChatID, "kind": r.Kind, "title": r.Title,
		"prompt": r.Prompt, "model": r.Model, "git_host": r.GitHost,
		"auto_activated": r.AutoActivated, "suspicious": r.Suspicious,
		"status": r.Status, "permission": r.Permission,
		"plan": map[string]any{
			"kind": r.Plan.Kind, "title": r.Plan.Title, "title_key": r.Plan.TitleKey, "steps": planSteps,
			"gate_at": r.Plan.GateAt, "write_summary": r.Plan.WriteSummary,
			"cmd_summary": r.Plan.CmdSummary,
		},
		"steps": steps, "files": files, "result": r.Result, "error": r.Error,
		"created_at": r.CreatedAt.Format("2006-01-02T15:04:05Z"),
		"updated_at": r.UpdatedAt.Format("2006-01-02T15:04:05Z"),
	}
}

// --- POST /api/v3/agent/detect ---

type agentDetectRequest struct {
	Prompt    string `json:"prompt"`
	AgentMode string `json:"agent_mode"` // auto | on | off
}

func (s *Server) handleAgentDetect(w http.ResponseWriter, r *http.Request) {
	var req agentDetectRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "invalid JSON body: "+err.Error())
		return
	}
	if strings.TrimSpace(req.Prompt) == "" {
		writeError(w, http.StatusBadRequest, "invalid_request", "prompt is required")
		return
	}
	det := agent.Detect(req.Prompt, req.AgentMode)
	writeJSON(w, http.StatusOK, map[string]any{
		"agent": det.Agent, "kind": det.Kind, "git_host": det.GitHost,
		"auto": det.Auto, "manual": det.Manual, "suspicious": det.Suspicious,
		"reason": det.Reason,
	})
}

// --- POST /api/v3/agent/runs ---

type agentCreateRunRequest struct {
	Prompt    string `json:"prompt"`
	Model     string `json:"model"`
	ChatID    string `json:"chat_id"`
	AgentMode string `json:"agent_mode"` // auto | on | off
}

func (s *Server) handleAgentCreateRun(w http.ResponseWriter, r *http.Request) {
	svc := s.requireAgent(w)
	if svc == nil {
		return
	}
	var req agentCreateRunRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "invalid JSON body: "+err.Error())
		return
	}
	run, det, err := svc.CreateRun(r.Context(), req.Prompt, req.Model, req.ChatID, req.AgentMode)
	if err != nil {
		if det != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{
				"error": map[string]any{"code": "not_agent_intent", "message": err.Error(), "type": "meguri_error"},
				"detection": map[string]any{
					"agent": det.Agent, "kind": det.Kind, "suspicious": det.Suspicious, "reason": det.Reason,
				},
			})
			return
		}
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, runToJSON(run))
}

// --- GET /api/v3/agent/runs ---

func (s *Server) handleAgentListRuns(w http.ResponseWriter, r *http.Request) {
	svc := s.requireAgent(w)
	if svc == nil {
		return
	}
	runs, err := svc.ListRuns(r.Context(), parseLimit(r, 50))
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	items := make([]any, 0, len(runs))
	for _, run := range runs {
		items = append(items, runToJSON(run))
	}
	writeJSON(w, http.StatusOK, map[string]any{"runs": items, "count": len(items)})
}

// --- GET /api/v3/agent/runs/{id} ---

func (s *Server) handleAgentGetRun(w http.ResponseWriter, r *http.Request) {
	svc := s.requireAgent(w)
	if svc == nil {
		return
	}
	run, err := svc.GetRun(r.Context(), r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusNotFound, "not_found", "agent run not found")
		return
	}
	writeJSON(w, http.StatusOK, runToJSON(run))
}

// --- POST /api/v3/agent/runs/{id}/permission ---

type agentPermissionRequest struct {
	Allow bool   `json:"allow"`
	Scope string `json:"scope"` // execute | push
}

func (s *Server) handleAgentPermission(w http.ResponseWriter, r *http.Request) {
	svc := s.requireAgent(w)
	if svc == nil {
		return
	}
	var req agentPermissionRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "invalid JSON body: "+err.Error())
		return
	}
	scope := strings.ToLower(strings.TrimSpace(req.Scope))
	if scope == "" {
		scope = "execute"
	}
	if scope != "execute" && scope != "push" {
		writeError(w, http.StatusBadRequest, "invalid_request", "scope must be execute or push")
		return
	}
	run, err := svc.Permission(r.Context(), r.PathValue("id"), req.Allow, scope)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, runToJSON(run))
}

// --- POST /api/v3/agent/runs/{id}/execute (SSE) ---

func (s *Server) handleAgentExecute(w http.ResponseWriter, r *http.Request) {
	svc := s.requireAgent(w)
	if svc == nil {
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, http.StatusInternalServerError, "internal", "streaming is not supported by this server")
		return
	}
	runID := r.PathValue("id")
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.WriteHeader(http.StatusOK)
	flush := func(payload any) {
		raw, _ := json.Marshal(payload)
		fmt.Fprintf(w, "data: %s\n\n", raw)
		flusher.Flush()
	}
	run, err := svc.Execute(r.Context(), runID, func(ev agent.Event) {
		flush(map[string]any{
			"type": ev.Type, "step": ev.Step, "status": ev.Status,
			"text": ev.Text, "note": ev.Note,
			"file": map[string]any{"path": ev.File.Path, "size": ev.File.Size},
		})
	})
	if err != nil {
		flush(map[string]any{"type": "error", "text": err.Error()})
		if run != nil {
			flush(map[string]any{"type": "run", "run": runToJSON(run)})
		}
		fmt.Fprint(w, "data: [DONE]\n\n")
		flusher.Flush()
		return
	}
	flush(map[string]any{"type": "run", "run": runToJSON(run)})
	fmt.Fprint(w, "data: [DONE]\n\n")
	flusher.Flush()
}

// --- GET /api/v3/agent/runs/{id}/preview ---

func (s *Server) handleAgentPreview(w http.ResponseWriter, r *http.Request) {
	svc := s.requireAgent(w)
	if svc == nil {
		return
	}
	rel := r.URL.Query().Get("path")
	if rel == "" {
		rel = "index.html"
	}
	abs, err := svc.PreviewPath(r.Context(), r.PathValue("id"), rel)
	if err != nil {
		writeError(w, http.StatusNotFound, "not_found", err.Error())
		return
	}
	w.Header().Set("X-Content-Type-Options", "nosniff")
	switch strings.ToLower(filepath.Ext(abs)) {
	case ".html":
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
	case ".css":
		w.Header().Set("Content-Type", "text/css; charset=utf-8")
	case ".js":
		w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
	case ".md":
		w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
	case ".json":
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
	default:
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	}
	http.ServeFile(w, r, abs)
}

// --- Git integrations ---

func (s *Server) handleAgentListIntegrations(w http.ResponseWriter, r *http.Request) {
	svc := s.requireAgent(w)
	if svc == nil {
		return
	}
	connected, err := svc.ListIntegrations(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	byHost := map[string]agent.Integration{}
	for _, c := range connected {
		byHost[c.Host] = c
	}
	hosts := make([]any, 0, len(agent.GitHostIDs()))
	for _, id := range agent.GitHostIDs() {
		h := agent.GitHosts[id]
		item := map[string]any{
			"host": id, "name": h.Name, "web_base": h.WebBase,
			"api_create": h.APICreate, "connected": false,
		}
		if c, ok := byHost[id]; ok {
			item["connected"] = true
			item["account_name"] = c.AccountName
			item["auth_kind"] = c.AuthKind
			item["base_url"] = c.BaseURL
			item["created_at"] = c.CreatedAt.Format("2006-01-02T15:04:05Z")
		}
		hosts = append(hosts, item)
	}
	writeJSON(w, http.StatusOK, map[string]any{"hosts": hosts, "count": len(connected)})
}

type agentConnectRequest struct {
	Host        string `json:"host"`
	AccountName string `json:"account_name"`
	AuthKind    string `json:"auth_kind"` // pat | oauth_token
	Token       string `json:"token"`
	BaseURL     string `json:"base_url"`
}

func (s *Server) handleAgentConnect(w http.ResponseWriter, r *http.Request) {
	svc := s.requireAgent(w)
	if svc == nil {
		return
	}
	var req agentConnectRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "invalid JSON body: "+err.Error())
		return
	}
	integ, err := svc.Connect(r.Context(), req.Host, req.AccountName, req.AuthKind, req.Token, req.BaseURL)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"host": integ.Host, "name": integ.Name, "account_name": integ.AccountName,
		"auth_kind": integ.AuthKind, "base_url": integ.BaseURL, "connected": true,
	})
}

func (s *Server) handleAgentDisconnect(w http.ResponseWriter, r *http.Request) {
	svc := s.requireAgent(w)
	if svc == nil {
		return
	}
	host := r.PathValue("host")
	if err := svc.Disconnect(r.Context(), host); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"host": host, "connected": false})
}

func (s *Server) handleAgentTestIntegration(w http.ResponseWriter, r *http.Request) {
	svc := s.requireAgent(w)
	if svc == nil {
		return
	}
	host := r.PathValue("host")
	login, err := svc.TestIntegration(r.Context(), host)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"host": host, "ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"host": host, "ok": true, "account": login})
}

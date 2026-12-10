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
// model adapters (Engine.ChatStream + memory injection, and the
// native tool-calling loop over Engine.Chat) are installed only
// when the service has no ChatStream / ChatTools yet, so tests
// can pass a fake draft function.
func (s *Server) SetAgent(svc *agent.Service) {
	s.Agent = svc
	if svc != nil && svc.ChatStream == nil {
		svc.ChatStream = s.agentChatStream
	}
	if svc != nil && svc.ChatTools == nil {
		svc.ChatTools = s.agentChatTools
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
// function, with shared-memory context injected like /v1 chat. It
// returns the call's real usage (C16): the Engine already recorded
// this call in usage_events / quota / budget, so Recorded is true
// and the agent run must not record it a second time.
func (s *Server) agentChatStream(ctx context.Context, model string, messages []providers.Message, onText func(string) error) (agent.ChatResult, error) {
	messages = s.memoryContextFor(ctx, messages)
	res, err := s.Engine.ChatStream(ctx, model, providers.ChatRequest{
		Model: model, Messages: messages, Stream: true,
	}, func(c providers.StreamChunk) error {
		if c.Content == "" {
			return nil
		}
		return onText(c.Content)
	})
	if err != nil {
		return agent.ChatResult{}, err
	}
	out := agent.ChatResult{
		Usage: agent.Usage{
			PromptTokens:     res.Response.Usage.PromptTokens,
			CompletionTokens: res.Response.Usage.CompletionTokens,
			TotalTokens:      res.Response.Usage.TotalTokens,
			Calls:            1,
		},
		Provider: res.Response.Provider,
		Model:    res.Response.Model,
		Recorded: true,
	}
	for _, t := range res.Tries {
		out.LatencyMs += t.Latency.Milliseconds()
	}
	if len(res.Tries) > 0 {
		out.AccountID = res.Tries[len(res.Tries)-1].AccountID
	}
	return out, nil
}

// agentChatTools is the native provider tool-calling loop (C12):
// it sends the tools to the model in the provider's own format
// (Engine.Chat with providers.ChatRequest.Tools), parses the
// provider's native tool_calls from the response, executes each
// one for real, and sends the results back for the next turn, up
// to agent.MaxToolIterations rounds. A provider with no native
// format makes Engine.Chat fail with
// providers.ErrToolsUnsupported (after trying every candidate),
// which execWrite turns into the honest structured fallback —
// never a "native" claim. Usage comes from the Engine, which
// already recorded every call, so Recorded is true and the agent
// run must not record it a second time (C16).
func (s *Server) agentChatTools(ctx context.Context, model string, messages []providers.Message, tools []agent.ToolDef, execute func(agent.ToolCall) (string, error), onText func(string) error) (agent.ChatResult, error) {
	messages = s.memoryContextFor(ctx, messages)
	providerTools := make([]providers.ToolDef, 0, len(tools))
	for _, t := range tools {
		providerTools = append(providerTools, providers.ToolDef{
			Name: t.Name, Description: t.Description, Parameters: t.Parameters,
		})
	}
	var total agent.ChatResult
	total.Recorded = true
	msgs := append([]providers.Message(nil), messages...)
	for round := 0; round < agent.MaxToolIterations; round++ {
		res, err := s.Engine.Chat(ctx, model, providers.ChatRequest{
			Model: model, Messages: msgs, Tools: providerTools,
		})
		if err != nil {
			return total, err
		}
		total.Usage.PromptTokens += res.Response.Usage.PromptTokens
		total.Usage.CompletionTokens += res.Response.Usage.CompletionTokens
		total.Usage.TotalTokens += res.Response.Usage.TotalTokens
		total.Usage.Calls++
		for _, t := range res.Tries {
			total.LatencyMs += t.Latency.Milliseconds()
		}
		total.Provider = res.Response.Provider
		total.Model = res.Response.Model
		if len(res.Tries) > 0 {
			total.AccountID = res.Tries[len(res.Tries)-1].AccountID
		}
		if len(res.Response.ToolCalls) == 0 {
			if res.Response.Content != "" {
				if err := onText(res.Response.Content); err != nil {
					return total, err
				}
			}
			return total, nil
		}
		if res.Response.Content != "" {
			if err := onText(res.Response.Content); err != nil {
				return total, err
			}
		}
		// The assistant turn that made the calls, then one tool
		// result message per call, each answering its own id.
		msgs = append(msgs, providers.Message{
			Role: "assistant", Content: res.Response.Content,
			ToolCalls: res.Response.ToolCalls,
		})
		for i, tc := range res.Response.ToolCalls {
			id := tc.ID
			if id == "" {
				id = fmt.Sprintf("call_%d", i)
			}
			result, execErr := execute(agent.ToolCall{Name: tc.Name, Arguments: tc.Args()})
			if execErr != nil {
				result = "error: " + execErr.Error()
			}
			msgs = append(msgs, providers.Message{Role: "tool", ToolCallID: id, Content: result})
		}
	}
	// Loop cap hit with the model still calling tools: stop
	// honestly instead of looping forever.
	return total, fmt.Errorf("agent: tool loop stopped after %d rounds with the model still calling tools", agent.MaxToolIterations)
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
		// C16: the run's real token/latency usage (zero when the
		// model reported none — never estimated), plus how the
		// model drove tools (C12) and the PR this run opened (C11).
		"usage": map[string]any{
			"prompt_tokens":     r.Usage.PromptTokens,
			"completion_tokens": r.Usage.CompletionTokens,
			"total_tokens":      r.Usage.TotalTokens,
			"latency_ms":        r.Usage.LatencyMs,
			"calls":             r.Usage.Calls,
		},
		"tool_mode":        r.ToolMode,
		"tool_calls":       r.ToolCalls,
		"pull_request_url": r.PRURL,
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

// --- Git pull requests + issues (C11) ---
//
// Handlers only: the routes are registered in Handler()
// (internal/api/api.go). Until the two lines below are added
// there, these handlers are reachable only through the agent run
// itself (the push step opens the PR and returns its URL in the
// run JSON):
//
//	mux.HandleFunc("GET /api/v3/agent/integrations/{host}/issues", s.handleAgentListIssues)
//	mux.HandleFunc("POST /api/v3/agent/integrations/{host}/pulls", s.handleAgentCreatePR)

// handleAgentListIssues answers GET .../issues?owner=&repo= with
// the repo's open issues from the connected account.
func (s *Server) handleAgentListIssues(w http.ResponseWriter, r *http.Request) {
	svc := s.requireAgent(w)
	if svc == nil {
		return
	}
	host := r.PathValue("host")
	owner := strings.TrimSpace(r.URL.Query().Get("owner"))
	repo := strings.TrimSpace(r.URL.Query().Get("repo"))
	if owner == "" || repo == "" {
		writeError(w, http.StatusBadRequest, "invalid_request", "owner and repo query parameters are required")
		return
	}
	issues, err := svc.ListIssues(r.Context(), host, owner, repo)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	items := make([]any, 0, len(issues))
	for _, it := range issues {
		items = append(items, map[string]any{
			"number": it.Number, "title": it.Title, "state": it.State,
			"url": it.URL, "author": it.Author,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"host": host, "owner": owner, "repo": repo, "issues": items, "count": len(items)})
}

type agentCreatePRRequest struct {
	Owner string `json:"owner"`
	Repo  string `json:"repo"`
	Title string `json:"title"`
	Head  string `json:"head"`
	Base  string `json:"base"`
	Body  string `json:"body"`
}

// handleAgentCreatePR answers POST .../pulls by opening a real
// pull request on the connected account and returning its URL.
func (s *Server) handleAgentCreatePR(w http.ResponseWriter, r *http.Request) {
	svc := s.requireAgent(w)
	if svc == nil {
		return
	}
	host := r.PathValue("host")
	var req agentCreatePRRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "invalid JSON body: "+err.Error())
		return
	}
	if strings.TrimSpace(req.Owner) == "" || strings.TrimSpace(req.Repo) == "" || strings.TrimSpace(req.Head) == "" {
		writeError(w, http.StatusBadRequest, "invalid_request", "owner, repo and head are required")
		return
	}
	prURL, err := svc.CreatePullRequest(r.Context(), host, req.Owner, req.Repo, agent.PullRequest{
		Title: req.Title, Head: req.Head, Base: req.Base, Body: req.Body,
	})
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"host": host, "owner": req.Owner, "repo": req.Repo,
		"head": req.Head, "url": prURL,
	})
}

// --- Git OAuth (C15) ---
//
// Handlers only: the routes are registered in Handler()
// (internal/api/api.go). Until the two lines below are added
// there, the flow is available at the service layer only:
//
//	mux.HandleFunc("POST /api/v3/agent/integrations/{host}/oauth/start", s.handleAgentGitOAuthStart)
//	mux.HandleFunc("POST /api/v3/agent/integrations/{host}/oauth/callback", s.handleAgentGitOAuthCallback)

type agentGitOAuthStartRequest struct {
	ClientID    string `json:"client_id"`
	RedirectURI string `json:"redirect_uri"`
}

// handleAgentGitOAuthStart answers POST .../oauth/start with the
// authorization URL the user opens in the browser.
func (s *Server) handleAgentGitOAuthStart(w http.ResponseWriter, r *http.Request) {
	svc := s.requireAgent(w)
	if svc == nil {
		return
	}
	host := r.PathValue("host")
	var req agentGitOAuthStartRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "invalid JSON body: "+err.Error())
		return
	}
	authURL, state, err := svc.StartGitOAuth(host, req.ClientID, req.RedirectURI)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"host": host, "authorization_url": authURL, "state": state,
	})
}

type agentGitOAuthCallbackRequest struct {
	Code         string `json:"code"`
	State        string `json:"state"`
	ClientSecret string `json:"client_secret"`
	RedirectURI  string `json:"redirect_uri"`
}

// handleAgentGitOAuthCallback answers POST .../oauth/callback by
// exchanging the code for a token and storing the connection
// (encrypted, auth_kind oauth_token). The token itself is never
// returned.
func (s *Server) handleAgentGitOAuthCallback(w http.ResponseWriter, r *http.Request) {
	svc := s.requireAgent(w)
	if svc == nil {
		return
	}
	host := r.PathValue("host")
	var req agentGitOAuthCallbackRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "invalid JSON body: "+err.Error())
		return
	}
	integ, err := svc.CompleteGitOAuth(r.Context(), host, req.Code, req.State, req.ClientSecret, req.RedirectURI)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"host": integ.Host, "name": integ.Name, "account_name": integ.AccountName,
		"auth_kind": integ.AuthKind, "connected": true,
	})
}

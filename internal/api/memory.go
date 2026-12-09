// Memory dashboard API (/api/v3/memory/*) for the v0.3.0 Memory
// slice.
//
// The front AI writes memory through POST, the user reviews the
// keeper's work through the events endpoints, and the keeper runs
// async/periodic (never per message) through /keeper/run. Nothing
// here hard-deletes: DELETE only archives, and LLM keeper proposals
// sit unreviewed until the user approves them.
package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"unicode"

	"github.com/21xthSerenade/meguri/internal/memory"
	"github.com/21xthSerenade/meguri/internal/observability"
	"github.com/21xthSerenade/meguri/internal/providers"
)

// memoryService returns the memory service, or nil when serve3 has
// not wired one (chat still works exactly as before in that case).
func (s *Server) memoryService() *memory.Service { return s.Memory }

// requireMemory writes a 503 when the memory service is not wired.
func (s *Server) requireMemory(w http.ResponseWriter) *memory.Service {
	svc := s.Memory
	if svc == nil {
		writeError(w, http.StatusServiceUnavailable, "memory_unavailable",
			"memory service is not configured on this server")
		return nil
	}
	return svc
}

func memoryJSON(w http.ResponseWriter, status int, v any) { writeJSON(w, status, v) }

func memoryToJSON(m memory.Memory) map[string]any {
	return map[string]any{
		"id": m.ID, "kind": m.Kind, "content": m.Content,
		"source": m.Source, "source_detail": m.SourceDetail,
		"importance": m.Importance, "pinned": m.Pinned, "status": m.Status,
		"created_at": m.CreatedAt.Format("2006-01-02T15:04:05Z"),
		"updated_at": m.UpdatedAt.Format("2006-01-02T15:04:05Z"),
	}
}

func eventToJSON(ev memory.MemoryEvent) map[string]any {
	return map[string]any{
		"id": ev.ID, "memory_id": ev.MemoryID, "action": ev.Action,
		"actor": ev.Actor, "before_text": ev.BeforeText, "after_text": ev.AfterText,
		"reason": ev.Reason, "reviewed": ev.Reviewed,
		"created_at": ev.CreatedAt.Format("2006-01-02T15:04:05Z"),
	}
}

func keeperRunToJSON(run memory.KeeperRun) map[string]any {
	return map[string]any{
		"id": run.ID, "mode": run.Mode, "model": run.Model, "status": run.Status,
		"merged": run.Merged, "superseded": run.Superseded, "proposals": run.Proposals,
		"archived": run.Archived, "attempts": run.Attempts, "error": run.Error,
		// created_at is the run's start: the UI renders dates from
		// it (C7). KeeperRun has no separate created column; the
		// run is created when it starts.
		"created_at":  run.StartedAt.Format("2006-01-02T15:04:05Z"),
		"started_at":  run.StartedAt.Format("2006-01-02T15:04:05Z"),
		"finished_at": run.FinishedAt.Format("2006-01-02T15:04:05Z"),
	}
}

func parseLimit(r *http.Request, def int) int {
	n, err := strconv.Atoi(r.URL.Query().Get("limit"))
	if err != nil || n <= 0 {
		return def
	}
	if n > 200 {
		return 200
	}
	return n
}

// queryTokens splits a list query into lowercase word tokens for
// the in-memory filter used when searching non-active memories.
func queryTokens(q string) []string {
	var out []string
	var cur strings.Builder
	flush := func() {
		if cur.Len() >= 2 {
			out = append(out, cur.String())
		}
		cur.Reset()
	}
	for _, r := range strings.ToLower(q) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			cur.WriteRune(r)
		} else {
			flush()
		}
	}
	flush()
	return out
}

// memoryMatchesTokens reports whether every query token appears in
// the memory's content or kind (case-insensitive substring match).
func memoryMatchesTokens(m memory.Memory, tokens []string) bool {
	hay := strings.ToLower(m.Content + " " + m.Kind)
	for _, tok := range tokens {
		if !strings.Contains(hay, tok) {
			return false
		}
	}
	return true
}

// --- GET /api/v3/memory ---

func (s *Server) handleMemoryList(w http.ResponseWriter, r *http.Request) {
	svc := s.requireMemory(w)
	if svc == nil {
		return
	}
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	kind := strings.TrimSpace(r.URL.Query().Get("kind"))
	status := strings.TrimSpace(r.URL.Query().Get("status"))
	if status == "" {
		status = "active"
	}
	limit := parseLimit(r, 50)
	var out []memory.Memory
	var err error
	if q != "" && status == "active" {
		out, err = svc.Store.Search(r.Context(), q, limit)
		if err == nil && kind != "" {
			filtered := out[:0]
			for _, m := range out {
				if m.Kind == kind {
					filtered = append(filtered, m)
				}
			}
			out = filtered
		}
	} else {
		// Search only ranks active memories, so a text query over
		// archived/superseded memories lists by status first and
		// filters by the query's tokens in memory (C8).
		out, err = svc.Store.List(r.Context(), memory.ListFilter{Kind: kind, Status: status, Limit: limit})
		if err == nil && q != "" {
			tokens := queryTokens(q)
			filtered := out[:0]
			for _, m := range out {
				if memoryMatchesTokens(m, tokens) {
					filtered = append(filtered, m)
				}
			}
			out = filtered
		}
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	items := make([]any, 0, len(out))
	for _, m := range out {
		items = append(items, memoryToJSON(m))
	}
	memoryJSON(w, http.StatusOK, map[string]any{"memories": items, "count": len(items)})
}

// --- POST /api/v3/memory ---

type createMemoryRequest struct {
	Kind    string `json:"kind"`
	Content string `json:"content"`
	// Importance arrives as raw JSON so the 1-5 UI scale can be told
	// apart from the 0-1 scale: an integer literal (1-5, what the
	// UI sends) converts, a decimal (0-1) passes through (C1).
	Importance json.RawMessage `json:"importance"`
	Source     string          `json:"source"`
}

func (s *Server) handleMemoryCreate(w http.ResponseWriter, r *http.Request) {
	svc := s.requireMemory(w)
	if svc == nil {
		return
	}
	var req createMemoryRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "invalid JSON body: "+err.Error())
		return
	}
	m := memory.Memory{
		Kind: strings.TrimSpace(req.Kind), Content: req.Content,
		Source: strings.TrimSpace(req.Source), Importance: 0.5,
	}
	if len(req.Importance) > 0 {
		v, err := memory.NormalizeImportanceJSON(req.Importance)
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
			return
		}
		m.Importance = v
	}
	created, err := svc.Store.Create(r.Context(), m)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	memoryJSON(w, http.StatusCreated, memoryToJSON(created))
}

// --- PATCH / DELETE /api/v3/memory/{id} ---

type patchMemoryRequest struct {
	Content    *string         `json:"content"`
	Kind       *string         `json:"kind"`
	Importance json.RawMessage `json:"importance"`
	Pinned     *bool           `json:"pinned"`
	Status     *string         `json:"status"`
}

func (s *Server) handleMemoryPatch(w http.ResponseWriter, r *http.Request) {
	svc := s.requireMemory(w)
	if svc == nil {
		return
	}
	id := r.PathValue("id")
	var req patchMemoryRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "invalid JSON body: "+err.Error())
		return
	}
	patch := memory.Patch{
		Content: req.Content, Kind: req.Kind,
		Pinned: req.Pinned, Status: req.Status,
	}
	if len(req.Importance) > 0 {
		v, err := memory.NormalizeImportanceJSON(req.Importance)
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
			return
		}
		patch.Importance = &v
	}
	updated, _, err := svc.Store.Update(r.Context(), id, patch, "user", "edited via dashboard")
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			writeError(w, http.StatusNotFound, "not_found", "memory not found")
			return
		}
		if strings.Contains(err.Error(), "memory: get") {
			writeError(w, http.StatusNotFound, "not_found", "memory not found")
			return
		}
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	memoryJSON(w, http.StatusOK, memoryToJSON(updated))
}

func (s *Server) handleMemoryDelete(w http.ResponseWriter, r *http.Request) {
	svc := s.requireMemory(w)
	if svc == nil {
		return
	}
	id := r.PathValue("id")
	archived, err := svc.Store.Archive(r.Context(), id, "user", "deleted via dashboard")
	if err != nil {
		if strings.Contains(err.Error(), "memory: get") {
			writeError(w, http.StatusNotFound, "not_found", "memory not found")
			return
		}
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	memoryJSON(w, http.StatusOK, memoryToJSON(archived))
}

// --- POST /api/v3/memory/bulk-archive ---
//
// Archives many memories at once (all active, or by kind / explicit
// ids). This is bulk-ARCHIVE, never bulk-delete: rows stay in the
// table with status archived and each one gets its own archive
// event, so the UI can list them back with ?status=archived (C9).
// Body: {"status":"active","kind":"fact"} or {"ids":["mem_..."]}.

type bulkArchiveRequest struct {
	Status string   `json:"status"`
	Kind   string   `json:"kind"`
	IDs    []string `json:"ids"`
}

func (s *Server) handleMemoryBulkArchive(w http.ResponseWriter, r *http.Request) {
	svc := s.requireMemory(w)
	if svc == nil {
		return
	}
	var req bulkArchiveRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "invalid JSON body: "+err.Error())
		return
	}
	if len(req.IDs) > 0 {
		ids := []string{}
		for _, id := range req.IDs {
			id = strings.TrimSpace(id)
			if id == "" {
				continue
			}
			m, err := svc.Store.Get(r.Context(), id)
			if err != nil {
				writeError(w, http.StatusNotFound, "not_found", fmt.Sprintf("memory %q not found", id))
				return
			}
			if m.Status == "archived" {
				continue
			}
			if _, err := svc.Store.Archive(r.Context(), id, "user", "bulk archive"); err != nil {
				writeError(w, http.StatusInternalServerError, "internal", err.Error())
				return
			}
			ids = append(ids, id)
		}
		memoryJSON(w, http.StatusOK, map[string]any{"archived": len(ids), "ids": ids})
		return
	}
	status := strings.TrimSpace(req.Status)
	if status == "" {
		status = "active"
	}
	ids, err := svc.Store.BulkArchive(r.Context(), status, strings.TrimSpace(req.Kind))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	memoryJSON(w, http.StatusOK, map[string]any{"archived": len(ids), "ids": ids})
}

// --- GET /api/v3/memory/export ---

func (s *Server) handleMemoryExport(w http.ResponseWriter, r *http.Request) {
	svc := s.requireMemory(w)
	if svc == nil {
		return
	}
	format := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("format")))
	if format == "" {
		format = "json"
	}
	memories, err := svc.Store.Export(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	switch format {
	case "json":
		items := make([]any, 0, len(memories))
		for _, m := range memories {
			items = append(items, memoryToJSON(m))
		}
		memoryJSON(w, http.StatusOK, map[string]any{"memories": items, "count": len(items)})
	case "md", "markdown":
		var b strings.Builder
		b.WriteString("# Meguri memory export\n\n")
		byKind := map[string][]memory.Memory{}
		var kinds []string
		for _, m := range memories {
			if _, ok := byKind[m.Kind]; !ok {
				kinds = append(kinds, m.Kind)
			}
			byKind[m.Kind] = append(byKind[m.Kind], m)
		}
		for _, kind := range kinds {
			fmt.Fprintf(&b, "## %s\n\n", kind)
			for _, m := range byKind[kind] {
				status := ""
				if m.Status != "active" {
					status = " (" + m.Status + ")"
				}
				fmt.Fprintf(&b, "- %s%s\n", m.Content, status)
			}
			b.WriteString("\n")
		}
		w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(b.String()))
	default:
		writeError(w, http.StatusBadRequest, "invalid_request", "format must be json or md")
	}
}

// --- GET /api/v3/memory/events ---
//
// The full edit log by default. The review queue is
// ?proposals_only=true (only unreviewed propose_create /
// propose_merge / propose_correct / propose_archive events, C2);
// ?action=... (comma-separated) and ?reviewed=0|1 narrow further.
// Ordinary create/update/archive events never match the queue.

func (s *Server) handleMemoryEvents(w http.ResponseWriter, r *http.Request) {
	svc := s.requireMemory(w)
	if svc == nil {
		return
	}
	filter := memory.ListEventsFilter{Limit: parseLimit(r, 50)}
	if v := strings.TrimSpace(r.URL.Query().Get("proposals_only")); v == "true" || v == "1" {
		filter.Actions = memory.ProposalActions
		unreviewed := false
		filter.Reviewed = &unreviewed
	} else {
		if v := strings.TrimSpace(r.URL.Query().Get("action")); v != "" {
			for _, a := range strings.Split(v, ",") {
				if a = strings.TrimSpace(a); a != "" {
					filter.Actions = append(filter.Actions, a)
				}
			}
		}
		if v := strings.TrimSpace(r.URL.Query().Get("reviewed")); v != "" {
			b := v == "1" || strings.EqualFold(v, "true")
			filter.Reviewed = &b
		}
	}
	events, err := svc.Store.ListEventsFiltered(r.Context(), filter)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	items := make([]any, 0, len(events))
	for _, ev := range events {
		items = append(items, eventToJSON(ev))
	}
	memoryJSON(w, http.StatusOK, map[string]any{"events": items, "count": len(items)})
}

// --- POST /api/v3/memory/events/{id}/review ---

type reviewEventRequest struct {
	Reviewed bool `json:"reviewed"`
	Apply    bool `json:"apply"`
}

func (s *Server) handleMemoryEventReview(w http.ResponseWriter, r *http.Request) {
	svc := s.requireMemory(w)
	if svc == nil {
		return
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "event id must be an integer")
		return
	}
	var req reviewEventRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "invalid JSON body: "+err.Error())
		return
	}
	if !req.Reviewed {
		writeError(w, http.StatusBadRequest, "invalid_request", "reviewed must be true to close a review")
		return
	}
	ev, err := svc.Store.GetEvent(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusNotFound, "not_found", "event not found")
		return
	}
	if ev.Reviewed {
		writeError(w, http.StatusBadRequest, "invalid_request", "event already reviewed")
		return
	}
	if req.Apply {
		// Approve: apply the pending LLM proposal, then log approval.
		if err := svc.Keeper.ApplyProposal(r.Context(), ev); err != nil {
			writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
			return
		}
		if err := svc.Store.MarkEventReviewed(r.Context(), id, true); err != nil {
			writeError(w, http.StatusInternalServerError, "internal", err.Error())
			return
		}
		_, _ = svc.Store.LogEvent(r.Context(), memory.MemoryEvent{
			MemoryID: ev.MemoryID, Action: "approve", Actor: "user",
			Reason: fmt.Sprintf("approved proposal event %d (%s)", ev.ID, ev.Action), Reviewed: true,
		})
		memoryJSON(w, http.StatusOK, map[string]any{"id": ev.ID, "reviewed": true, "applied": true})
		return
	}
	// Reject: just mark reviewed and log the rejection.
	if err := svc.Store.MarkEventReviewed(r.Context(), id, true); err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	_, _ = svc.Store.LogEvent(r.Context(), memory.MemoryEvent{
		MemoryID: ev.MemoryID, Action: "reject", Actor: "user",
		Reason: fmt.Sprintf("rejected proposal event %d (%s)", ev.ID, ev.Action), Reviewed: true,
	})
	memoryJSON(w, http.StatusOK, map[string]any{"id": ev.ID, "reviewed": true, "applied": false})
}

// --- POST /api/v3/memory/keeper/run ---

type keeperRunRequest struct {
	Mode  string `json:"mode"`
	Model string `json:"model"`
}

func (s *Server) handleMemoryKeeperRun(w http.ResponseWriter, r *http.Request) {
	svc := s.requireMemory(w)
	if svc == nil {
		return
	}
	var req keeperRunRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "invalid JSON body: "+err.Error())
		return
	}
	mode := strings.ToLower(strings.TrimSpace(req.Mode))
	if mode == "" {
		mode = "rules"
	}
	var run memory.KeeperRun
	var err error
	switch mode {
	case "rules":
		run, err = svc.Keeper.RunRules(r.Context())
	case "llm":
		if svc.Keeper.ChatFunc == nil {
			writeError(w, http.StatusBadRequest, "invalid_request",
				"llm keeper needs a connected account/model")
			return
		}
		model := strings.TrimSpace(req.Model)
		if model == "" {
			if st, serr := svc.Settings(r.Context()); serr == nil && st.KeeperModel != "" {
				model = st.KeeperModel
			} else {
				model = "auto"
			}
		}
		run, err = svc.Keeper.RunLLM(r.Context(), model)
	default:
		writeError(w, http.StatusBadRequest, "invalid_request", "mode must be rules or llm")
		return
	}
	if err != nil {
		// The run was recorded as failed; report it honestly.
		memoryJSON(w, http.StatusOK, keeperRunToJSON(run))
		return
	}
	memoryJSON(w, http.StatusOK, keeperRunToJSON(run))
}

// --- GET /api/v3/memory/keeper/runs ---

func (s *Server) handleMemoryKeeperRuns(w http.ResponseWriter, r *http.Request) {
	svc := s.requireMemory(w)
	if svc == nil {
		return
	}
	runs, err := svc.Store.ListKeeperRuns(r.Context(), parseLimit(r, 50))
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	items := make([]any, 0, len(runs))
	for _, run := range runs {
		items = append(items, keeperRunToJSON(run))
	}
	memoryJSON(w, http.StatusOK, map[string]any{"runs": items, "count": len(items)})
}

// --- GET / POST /api/v3/memory/settings ---

func (s *Server) handleMemorySettingsGet(w http.ResponseWriter, r *http.Request) {
	svc := s.requireMemory(w)
	if svc == nil {
		return
	}
	st, err := svc.Settings(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	memoryJSON(w, http.StatusOK, memorySettingsJSON(svc, r, st))
}

// memorySettingsJSON renders the settings plus the keeper's
// schedule and last-run timestamp, so the UI can show "Terakhir
// dijalankan: ..." without a second call (C4). keeper_last_run is
// null when the keeper has never run.
func memorySettingsJSON(svc *memory.Service, r *http.Request, st memory.Settings) map[string]any {
	out := map[string]any{
		"enabled": st.Enabled, "context_budget_tokens": st.ContextBudgetTokens,
		"keeper_llm_enabled": st.KeeperLLMEnabled, "keeper_model": st.KeeperModel,
		"keeper_schedule": st.KeeperSchedule, "keeper_last_run": nil,
	}
	if last, found, err := svc.KeeperLastRun(r.Context()); err == nil && found {
		out["keeper_last_run"] = last.FinishedAt.Format("2006-01-02T15:04:05Z")
		out["keeper_last_run_mode"] = last.Mode
		out["keeper_last_run_status"] = last.Status
	}
	return out
}

type memorySettingsRequest struct {
	Enabled             *bool   `json:"enabled"`
	ContextBudgetTokens *int    `json:"context_budget_tokens"`
	KeeperLLMEnabled    *bool   `json:"keeper_llm_enabled"`
	KeeperModel         *string `json:"keeper_model"`
	KeeperSchedule      *string `json:"keeper_schedule"`
}

func (s *Server) handleMemorySettingsPost(w http.ResponseWriter, r *http.Request) {
	svc := s.requireMemory(w)
	if svc == nil {
		return
	}
	var req memorySettingsRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "invalid JSON body: "+err.Error())
		return
	}
	st, err := svc.Settings(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	if req.Enabled != nil {
		st.Enabled = *req.Enabled
	}
	if req.ContextBudgetTokens != nil {
		if *req.ContextBudgetTokens <= 0 {
			writeError(w, http.StatusBadRequest, "invalid_request", "context_budget_tokens must be > 0")
			return
		}
		st.ContextBudgetTokens = *req.ContextBudgetTokens
	}
	if req.KeeperLLMEnabled != nil {
		st.KeeperLLMEnabled = *req.KeeperLLMEnabled
	}
	if req.KeeperModel != nil {
		st.KeeperModel = strings.TrimSpace(*req.KeeperModel)
	}
	if req.KeeperSchedule != nil {
		schedule := strings.ToLower(strings.TrimSpace(*req.KeeperSchedule))
		if !memory.ValidKeeperSchedule(schedule) {
			writeError(w, http.StatusBadRequest, "invalid_request", "keeper_schedule must be daily or weekly")
			return
		}
		st.KeeperSchedule = schedule
	}
	if err := svc.SaveSettings(r.Context(), st); err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	// C6: re-wire the keeper LLM from the just-saved settings, so
	// enabling LLM (or changing its model) works immediately with
	// no restart. Best effort: when no provider is wired the
	// ChatFunc stays nil and LLM keeper runs keep failing honestly.
	_ = svc.ApplyKeeperLLMSettings(r.Context())
	memoryJSON(w, http.StatusOK, memorySettingsJSON(svc, r, st))
}

// extractMemoryProposals runs the front-AI auto-write extractor
// over one full chat turn: the user's message and the assistant's
// reply. Best-effort and never fails the chat: proposals are
// unreviewed by design, and a failure here only means nothing was
// proposed this turn.
func (s *Server) extractMemoryProposals(ctx context.Context, userContent, assistantContent string) {
	if s.Memory == nil || (strings.TrimSpace(userContent) == "" && strings.TrimSpace(assistantContent) == "") {
		return
	}
	if _, err := s.Memory.ExtractProposalsFromTurn(ctx, userContent, assistantContent); err != nil && s.Logger != nil {
		s.Logger.Warn("memory auto-write failed", observability.F("err", err))
	}
}

// memoryContextFor augments chat messages with retrieved shared
// memory, when the memory service is wired and enabled. It returns a
// NEW slice: the stored messages are never mutated. The context block
// is prepended as one system message, ahead of the user's messages,
// so the model sees saved facts before the current turn. An empty
// query (no user message) or no matching memory returns the messages
// unchanged. Streaming callers receive the already-augmented request,
// so streams and non-streams inject identically.
func (s *Server) memoryContextFor(ctx context.Context, messages []providers.Message) []providers.Message {
	if s.Memory == nil || len(messages) == 0 {
		return messages
	}
	query := ""
	for i := len(messages) - 1; i >= 0; i-- {
		if messages[i].Role == "user" {
			query = messages[i].Content
			break
		}
	}
	if strings.TrimSpace(query) == "" {
		return messages
	}
	block, err := s.Memory.ContextBlock(ctx, query)
	if err != nil || block == "" {
		return messages
	}
	out := make([]providers.Message, 0, len(messages)+1)
	out = append(out, providers.Message{Role: "system", Content: block})
	out = append(out, messages...)
	return out
}

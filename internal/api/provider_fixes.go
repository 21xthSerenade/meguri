// Provider/quota/pricing fixes (B03-B15, A17): the dashboard API for
// account patching, provider Advanced, activity, model grid,
// rotation, combos, manual quota, live quota refresh, budget cap and
// manual prices. All state is persisted in SQLite (provider_accounts
// columns, smart_combos tables, or the settings KV) and applied to
// the live Engine/Selector immediately, so a restart keeps it.
package api

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/21xthSerenade/meguri/internal/accounts"
	"github.com/21xthSerenade/meguri/internal/budget"
	"github.com/21xthSerenade/meguri/internal/db"
	"github.com/21xthSerenade/meguri/internal/pricing"
	"github.com/21xthSerenade/meguri/internal/providers"
	"github.com/21xthSerenade/meguri/internal/quota"
	"github.com/21xthSerenade/meguri/internal/router"
)

// dbOrNil returns the engine's DB, or nil when the engine was built
// without one (unit tests without persistence still work for the
// in-memory parts; DB-backed handlers answer 503).
func (s *Server) dbOrNil() *db.DB {
	if s.Engine == nil {
		return nil
	}
	return s.Engine.DB
}

// --- B03: PATCH /api/v3/accounts/{id} ---

type patchAccountRequest struct {
	Enabled         *bool   `json:"enabled"`
	Nickname        *string `json:"nickname"`
	DefaultModel    *string `json:"default_model"`
	ThinkingLevel   *string `json:"thinking_level"`
	RoundRobinOrder *int    `json:"round_robin_order"`
}

func (s *Server) handlePatchAccount(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	acct := s.Accounts.Get(id)
	if acct == nil {
		writeError(w, http.StatusNotFound, "not_found", "unknown account "+id)
		return
	}
	var req patchAccountRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "invalid JSON body: "+err.Error())
		return
	}
	ctx := r.Context()
	if req.Enabled != nil {
		if err := s.Accounts.SetEnabled(ctx, id, *req.Enabled); err != nil {
			writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
			return
		}
	}
	if req.Nickname != nil {
		if err := s.Accounts.SetNickname(ctx, id, *req.Nickname); err != nil {
			writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
			return
		}
	}
	if req.DefaultModel != nil {
		if err := s.Accounts.SetDefaultModel(ctx, id, *req.DefaultModel); err != nil {
			writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
			return
		}
	}
	if req.ThinkingLevel != nil {
		if err := s.Accounts.SetThinkingLevel(ctx, id, *req.ThinkingLevel); err != nil {
			writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
			return
		}
	}
	if req.RoundRobinOrder != nil {
		acct.RoundRobinOrder = *req.RoundRobinOrder
		if d := s.dbOrNil(); d != nil {
			if err := d.UpdateAccount(ctx, acct.ProviderAccount); err != nil {
				writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
				return
			}
		}
	}
	acct = s.Accounts.Get(id)
	writeJSON(w, http.StatusOK, map[string]any{
		"id":                acct.ID,
		"provider_id":       acct.ProviderID,
		"name":              acct.DisplayName(),
		"nickname":          acct.Nickname,
		"enabled":           acct.Enabled,
		"default_model":     acct.DefaultModel,
		"thinking_level":    acct.ThinkingLevel,
		"round_robin_order": acct.RoundRobinOrder,
	})
}

// --- B04/B05: PATCH /api/v3/providers/{id} and /advanced ---

type patchProviderRequest struct {
	DefaultModel   *string           `json:"default_model"`
	CustomEndpoint *string           `json:"custom_endpoint"`
	CustomHeaders  map[string]string `json:"custom_headers"`
	ThinkingLevel  *string           `json:"thinking_level"`
	Disabled       *bool             `json:"disabled"`
}

func (s *Server) handlePatchProvider(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if _, err := providers.DefaultRegistry().BuildFresh(id, providers.Config{}); err != nil {
		// Unknown provider ids are still allowed when the provider
		// row already exists (e.g. a test registry); otherwise 404.
		if d := s.dbOrNil(); d == nil {
			writeError(w, http.StatusNotFound, "not_found", "unknown provider "+id)
			return
		} else if _, err := d.GetProvider(r.Context(), id); err != nil {
			writeError(w, http.StatusNotFound, "not_found", "unknown provider "+id)
			return
		}
	}
	var req patchProviderRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "invalid JSON body: "+err.Error())
		return
	}
	ctx := r.Context()
	d := s.dbOrNil()
	if req.DefaultModel != nil {
		if d == nil {
			writeError(w, http.StatusServiceUnavailable, "no_db", "provider defaults need the database")
			return
		}
		if *req.DefaultModel == "" {
			if err := d.DeleteSetting(ctx, "default_model:"+id); err != nil {
				writeError(w, http.StatusInternalServerError, "internal", err.Error())
				return
			}
		} else {
			if err := d.SetSetting(ctx, "default_model:"+id, *req.DefaultModel); err != nil {
				writeError(w, http.StatusInternalServerError, "internal", err.Error())
				return
			}
		}
		if s.Engine != nil && s.Engine.Selector != nil {
			if s.Engine.Selector.ProviderDefaults == nil {
				s.Engine.Selector.ProviderDefaults = map[string]string{}
			}
			if *req.DefaultModel == "" {
				delete(s.Engine.Selector.ProviderDefaults, id)
			} else {
				s.Engine.Selector.ProviderDefaults[id] = *req.DefaultModel
			}
		}
	}
	// Advanced: endpoint + headers + thinking are saved together so
	// the provider detail page can save them in one call.
	if req.CustomEndpoint != nil || req.CustomHeaders != nil || req.ThinkingLevel != nil {
		endpoint := ""
		headers := map[string]string{}
		thinking := ""
		if row, err := s.Accounts.ProviderRow(ctx, id); err == nil {
			endpoint = row.CustomEndpoint
			if endpoint == "" {
				endpoint = row.BaseURL
			}
			if row.CustomHeaders != "" && row.CustomHeaders != "{}" {
				_ = json.Unmarshal([]byte(row.CustomHeaders), &headers)
			}
			thinking = row.ThinkingLevel
		}
		if req.CustomEndpoint != nil {
			endpoint = *req.CustomEndpoint
		}
		if req.CustomHeaders != nil {
			headers = req.CustomHeaders
		}
		if req.ThinkingLevel != nil {
			thinking = *req.ThinkingLevel
		}
		if err := s.Accounts.SetProviderAdvanced(ctx, id, endpoint, headers, thinking); err != nil {
			writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
			return
		}
	}
	if req.Disabled != nil {
		if err := s.Accounts.SetProviderDisabled(ctx, id, *req.Disabled); err != nil {
			writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
			return
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"id":              id,
		"default_model":   req.DefaultModel,
		"custom_endpoint": req.CustomEndpoint,
		"thinking_level":  req.ThinkingLevel,
		"disabled":        req.Disabled,
	})
}

// --- B06: GET /api/v3/activity ---

func (s *Server) handleActivity(w http.ResponseWriter, r *http.Request) {
	d := s.dbOrNil()
	if d == nil {
		writeError(w, http.StatusServiceUnavailable, "no_db", "activity needs the database")
		return
	}
	accountID := r.URL.Query().Get("account_id")
	providerID := r.URL.Query().Get("provider_id")
	limit := 50
	if raw := r.URL.Query().Get("limit"); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 && n <= 500 {
			limit = n
		}
	}
	events, err := d.RecentUsage(r.Context(), accountID, providerID, limit)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	out := []any{}
	for _, e := range events {
		out = append(out, map[string]any{
			"id":                e.ID,
			"account_id":        e.AccountID,
			"provider_id":       e.ProviderID,
			"model":             e.Model,
			"prompt_tokens":     e.PromptTokens,
			"completion_tokens": e.CompletionTokens,
			"total_tokens":      e.TotalTokens,
			"latency_ms":        e.LatencyMs,
			"success":           e.Success,
			"error":             e.Error,
			"created_at":        e.CreatedAt,
		})
	}
	// Last-used per account (for the account cards).
	lastUsed := map[string]any{}
	seen := map[string]bool{}
	for _, a := range s.Accounts.All() {
		if seen[a.ID] {
			continue
		}
		seen[a.ID] = true
		if accountID != "" && a.ID != accountID {
			continue
		}
		if providerID != "" && a.ProviderID != providerID {
			continue
		}
		t, err := d.LastUsed(r.Context(), a.ID)
		if err != nil || t.IsZero() {
			lastUsed[a.ID] = nil
			continue
		}
		lastUsed[a.ID] = t.Format(time.RFC3339)
	}
	writeJSON(w, http.StatusOK, map[string]any{"events": out, "last_used": lastUsed})
}

// --- B07: GET /api/v3/models (all providers, incl. no-account) ---

func (s *Server) handleModelsV3(w http.ResponseWriter, r *http.Request) {
	listed := s.Engine.AllModels(r.Context())
	out := []any{}
	for _, m := range listed {
		// Per-account toggle state for this provider+model (B07:
		// toggles are per-account, not only the first account).
		perAccount := []any{}
		for _, a := range s.Accounts.ForProvider(m.ProviderID) {
			perAccount = append(perAccount, map[string]any{
				"account_id": a.ID,
				"enabled":    a.ModelEnabled(m.Model.ID),
				"default":    a.DefaultModel == m.Model.ID,
			})
		}
		out = append(out, map[string]any{
			"id":             m.Model.ID,
			"provider_id":    m.ProviderID,
			"provider_name":  m.ProviderName,
			"tier":           string(m.Tier),
			"display_name":   m.Model.DisplayName,
			"context_tokens": m.Model.ContextTokens,
			"free":           m.Model.Free,
			"free_known":     m.Model.FreeKnown,
			"deprecated":     m.Model.Deprecated,
			"enabled":        m.Enabled,
			"accounts":       perAccount,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"models": out})
}

// --- B10: POST /api/v3/rotation ---

type rotationPostRequest struct {
	ProviderID string   `json:"provider_id"`
	Enabled    *bool    `json:"enabled"`
	Mode       string   `json:"mode"`
	Order      []string `json:"order"`
}

func (s *Server) handleRotationPost(w http.ResponseWriter, r *http.Request) {
	d := s.dbOrNil()
	if d == nil {
		writeError(w, http.StatusServiceUnavailable, "no_db", "rotation settings need the database")
		return
	}
	var req rotationPostRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "invalid JSON body: "+err.Error())
		return
	}
	if strings.TrimSpace(req.ProviderID) == "" {
		writeError(w, http.StatusBadRequest, "invalid_request", "provider_id is required")
		return
	}
	ctx := r.Context()
	cfg, err := router.UnmarshalRRConfig(req.ProviderID, "")
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	if raw, found, err := d.GetSetting(ctx, router.RRConfigKey(req.ProviderID)); err == nil && found {
		if c, err := router.UnmarshalRRConfig(req.ProviderID, raw); err == nil {
			cfg = c
		}
	}
	if req.Enabled != nil {
		cfg.Enabled = *req.Enabled
	}
	if req.Mode != "" {
		switch router.RRMode(req.Mode) {
		case router.RRSequential, router.RRRandom, router.RRMostQuotaFirst:
			cfg.Mode = router.RRMode(req.Mode)
		default:
			writeError(w, http.StatusBadRequest, "invalid_request", "mode must be sequential, random or most-quota-first")
			return
		}
	}
	if req.Order != nil {
		cfg.Order = req.Order
	}
	raw, err := router.MarshalRRConfig(cfg)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	if err := d.SetSetting(ctx, router.RRConfigKey(req.ProviderID), raw); err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	if s.Engine != nil && s.Engine.Selector != nil {
		s.Engine.Selector.SetRRConfig(cfg)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"provider_id": cfg.ProviderID,
		"enabled":     cfg.Enabled,
		"mode":        string(cfg.Mode),
		"order":       cfg.Order,
	})
}

// --- B11: Smart Combos CRUD + use ---

type comboCreateRequest struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Members []struct {
		ProviderID string `json:"provider_id"`
		Model      string `json:"model"`
	} `json:"members"`
}

func (s *Server) handleCombos(w http.ResponseWriter, r *http.Request) {
	d := s.dbOrNil()
	if d == nil {
		writeError(w, http.StatusServiceUnavailable, "no_db", "combos need the database")
		return
	}
	ctx := r.Context()
	if r.Method == http.MethodGet {
		combos, err := d.ListCombos(ctx)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal", err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"combos": combosToJSON(combos)})
		return
	}
	// POST: create.
	var req comboCreateRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "invalid JSON body: "+err.Error())
		return
	}
	if strings.TrimSpace(req.ID) == "" || strings.TrimSpace(req.Name) == "" || len(req.Members) == 0 {
		writeError(w, http.StatusBadRequest, "invalid_request", "id, name and at least one member are required")
		return
	}
	c := db.Combo{ID: req.ID, Name: req.Name}
	for _, m := range req.Members {
		if strings.TrimSpace(m.ProviderID) == "" || strings.TrimSpace(m.Model) == "" {
			writeError(w, http.StatusBadRequest, "invalid_request", "every member needs provider_id and model")
			return
		}
		c.Members = append(c.Members, db.ComboMember{ProviderID: m.ProviderID, Model: m.Model})
	}
	if err := d.CreateCombo(ctx, c); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"combo": comboToJSON(c)})
}

func combosToJSON(combos []db.Combo) []any {
	out := []any{}
	for _, c := range combos {
		out = append(out, comboToJSON(c))
	}
	return out
}

func comboToJSON(c db.Combo) map[string]any {
	members := []any{}
	for _, m := range c.Members {
		members = append(members, map[string]any{"provider_id": m.ProviderID, "model": m.Model})
	}
	return map[string]any{"id": c.ID, "name": c.Name, "members": members}
}

func (s *Server) handleComboDelete(w http.ResponseWriter, r *http.Request) {
	d := s.dbOrNil()
	if d == nil {
		writeError(w, http.StatusServiceUnavailable, "no_db", "combos need the database")
		return
	}
	id := r.PathValue("id")
	if err := d.DeleteCombo(r.Context(), id); err != nil {
		writeError(w, http.StatusNotFound, "not_found", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"deleted": id})
}

func (s *Server) handleComboUse(w http.ResponseWriter, r *http.Request) {
	d := s.dbOrNil()
	if d == nil {
		writeError(w, http.StatusServiceUnavailable, "no_db", "combos need the database")
		return
	}
	id := r.PathValue("id")
	c, err := d.GetCombo(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusNotFound, "not_found", "unknown combo "+id)
		return
	}
	var req chatCompletionsRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "invalid JSON body: "+err.Error())
		return
	}
	if len(req.Messages) == 0 {
		writeError(w, http.StatusBadRequest, "invalid_request", "messages must not be empty")
		return
	}
	combo := &router.Combo{ID: c.ID, Name: c.Name}
	for _, m := range c.Members {
		combo.Members = append(combo.Members, router.ComboMember{ProviderID: m.ProviderID, Model: m.Model})
	}
	chatReq := providers.ChatRequest{Model: "combo:" + c.ID, Temperature: req.Temperature, MaxTokens: req.MaxTokens}
	for _, m := range req.Messages {
		chatReq.Messages = append(chatReq.Messages, providers.Message{Role: m.Role, Content: m.Content})
	}
	res, err := s.Engine.ChatCombo(r.Context(), combo, chatReq)
	if err != nil {
		s.writeRouterError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"id":      "chatcmpl-" + newRequestID(),
		"object":  "chat.completion",
		"created": time.Now().Unix(),
		"model":   res.Response.Model,
		"combo":   c.ID,
		"choices": []any{map[string]any{
			"index":         0,
			"message":       map[string]any{"role": "assistant", "content": res.Response.Content},
			"finish_reason": "stop",
		}},
		"usage": map[string]any{
			"prompt_tokens":     res.Response.Usage.PromptTokens,
			"completion_tokens": res.Response.Usage.CompletionTokens,
			"total_tokens":      res.Response.Usage.TotalTokens,
		},
		"meguri": meguriMeta(s.Engine, res),
	})
}

// --- B12: manual quota + live quota refresh ---

type manualQuotaRequest struct {
	AccountID string `json:"account_id"`
	Limit     int64  `json:"limit"`
	ResetAt   string `json:"reset_at"` // RFC3339, "" when unknown
}

func (s *Server) handleQuotaManual(w http.ResponseWriter, r *http.Request) {
	var req manualQuotaRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "invalid JSON body: "+err.Error())
		return
	}
	if strings.TrimSpace(req.AccountID) == "" {
		writeError(w, http.StatusBadRequest, "invalid_request", "account_id is required")
		return
	}
	if req.Limit < 0 {
		writeError(w, http.StatusBadRequest, "invalid_request", "limit must be >= 0")
		return
	}
	var reset time.Time
	if req.ResetAt != "" {
		t, err := time.Parse(time.RFC3339, req.ResetAt)
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid_request", "reset_at must be RFC3339")
			return
		}
		reset = t
	}
	if err := s.Accounts.SetManualQuota(r.Context(), req.AccountID, req.Limit, req.ResetAt); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	if req.Limit > 0 {
		acct := s.Accounts.Get(req.AccountID)
		providerID := ""
		if acct != nil {
			providerID = acct.ProviderID
		}
		s.Engine.Quota.SetLimit(req.AccountID, providerID, req.Limit, reset)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"account_id": req.AccountID, "limit": req.Limit, "reset_at": req.ResetAt, "source": "manual",
	})
}

type quotaRefreshRequest struct {
	AccountID string `json:"account_id"` // "" means all accounts
}

func (s *Server) handleQuotaRefresh(w http.ResponseWriter, r *http.Request) {
	var req quotaRefreshRequest
	_ = json.NewDecoder(r.Body).Decode(&req) // empty body = all accounts
	ctx := r.Context()
	targets := s.Accounts.All()
	if req.AccountID != "" {
		acct := s.Accounts.Get(req.AccountID)
		if acct == nil {
			writeError(w, http.StatusNotFound, "not_found", "unknown account "+req.AccountID)
			return
		}
		targets = []*accounts.Account{acct}
	}
	out := []any{}
	for _, acct := range targets {
		item := map[string]any{"account_id": acct.ID, "provider_id": acct.ProviderID}
		key, err := s.Accounts.APIKeyFor(ctx, acct.ID)
		if err != nil {
			item["error"] = "no api key on file, cannot fetch live quota: " + err.Error()
			out = append(out, item)
			continue
		}
		live, err := quota.FetchLive(ctx, acct.ProviderID, key, nil)
		if err != nil {
			item["error"] = err.Error()
			item["limit_known"] = false
			out = append(out, item)
			continue
		}
		item["source"] = live.Source
		item["units"] = live.Units
		if live.Units == "usd-cents" {
			// Credit balance, not a token quota: report it as
			// credits, never as a token limit/percent.
			item["credit_used_cents"] = live.Used
			item["credit_limit_cents"] = live.Limit
			item["limit_known"] = false
			item["note"] = "OpenRouter reports a USD credit balance, not a token quota; use a manual token limit for the quota bar"
		} else if live.LimitKnown {
			s.Engine.Quota.SetLimit(acct.ID, acct.ProviderID, live.Limit, live.ResetAt)
			item["limit"] = live.Limit
			item["limit_known"] = true
		} else {
			item["limit_known"] = false
			item["used_tokens_reported"] = live.Used
			item["note"] = "provider reports usage but no quota limit; quota stays limit-unknown, use a manual limit for the bar"
		}
		out = append(out, item)
	}
	writeJSON(w, http.StatusOK, map[string]any{"results": out})
}

// --- B13: manual price override ---

type manualPriceRequest struct {
	ProviderID  string  `json:"provider_id"`
	Model       string  `json:"model"`
	InputPer1M  float64 `json:"input_per_1m"`
	CachedInput float64 `json:"cached_input_per_1m"`
	OutputPer1M float64 `json:"output_per_1m"`
}

func manualPriceKey(providerID, model string) string {
	return "price:manual:" + providerID + ":" + model
}

func (s *Server) handlePricingManual(w http.ResponseWriter, r *http.Request) {
	if s.Engine == nil || s.Engine.Pricing == nil {
		writeError(w, http.StatusServiceUnavailable, "no_pricing", "pricing is not wired")
		return
	}
	var req manualPriceRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "invalid JSON body: "+err.Error())
		return
	}
	if strings.TrimSpace(req.ProviderID) == "" || strings.TrimSpace(req.Model) == "" {
		writeError(w, http.StatusBadRequest, "invalid_request", "provider_id and model are required")
		return
	}
	if req.InputPer1M < 0 || req.CachedInput < 0 || req.OutputPer1M < 0 {
		writeError(w, http.StatusBadRequest, "invalid_request", "prices must be >= 0")
		return
	}
	p := pricing.Price{
		Input: req.InputPer1M, CachedInput: req.CachedInput, Output: req.OutputPer1M,
		Known: true, Manual: true,
		Source:    "manual override (user-entered, not a live fetch)",
		UpdatedAt: time.Now(),
	}
	raw, _ := json.Marshal(p)
	if d := s.dbOrNil(); d != nil {
		if err := d.SetSetting(r.Context(), manualPriceKey(req.ProviderID, req.Model), string(raw)); err != nil {
			writeError(w, http.StatusInternalServerError, "internal", err.Error())
			return
		}
	}
	s.Engine.Pricing.SetManualPrice(req.ProviderID, req.Model, p)
	writeJSON(w, http.StatusOK, map[string]any{
		"provider_id": req.ProviderID, "model": req.Model,
		"input_per_1m": req.InputPer1M, "cached_input_per_1m": req.CachedInput,
		"output_per_1m": req.OutputPer1M, "manual": true,
		"source": p.Source,
	})
}

// --- B14: POST /api/v3/budget ---

type budgetPostRequest struct {
	MonthlyLimit float64 `json:"monthly_limit"`
	Currency     string  `json:"currency"`
	// Clear removes the cap entirely.
	Clear bool `json:"clear"`
}

func (s *Server) handleBudgetPost(w http.ResponseWriter, r *http.Request) {
	d := s.dbOrNil()
	if d == nil {
		writeError(w, http.StatusServiceUnavailable, "no_db", "budget needs the database")
		return
	}
	var req budgetPostRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "invalid JSON body: "+err.Error())
		return
	}
	ctx := r.Context()
	if req.Clear || req.MonthlyLimit <= 0 {
		// Removing the cap: delete the stored row and clear the live cap.
		_ = d.DeleteBudget(ctx, "monthly")
		if s.Engine != nil {
			s.Engine.Budget = nil
			if s.Engine.Selector != nil {
				s.Engine.Selector.Budget = nil
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{"monthly_limit": nil, "cap": false})
		return
	}
	currency := strings.ToUpper(strings.TrimSpace(req.Currency))
	if currency == "" {
		currency = "USD"
	}
	row := db.Budget{ID: "monthly", Name: "Monthly cap", Scope: "monthly", Amount: req.MonthlyLimit, Currency: currency, Period: "monthly"}
	if _, err := d.GetBudget(ctx, "monthly"); err != nil {
		if err := d.CreateBudget(ctx, row); err != nil {
			writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
			return
		}
	} else if err := d.UpdateBudget(ctx, row); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	b := budget.NewBudget(req.MonthlyLimit, currency)
	if s.Engine != nil {
		s.Engine.Budget = &b
		if s.Engine.Selector != nil {
			s.Engine.Selector.Budget = &b
		}
	}
	spent := 0.0
	if s.Engine != nil && s.Engine.Ledger != nil {
		spent = s.Engine.Ledger.Total()
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"monthly_limit": req.MonthlyLimit, "currency": currency,
		"spent": spent, "remaining": b.Remaining(spent),
		"percent_used": b.PercentUsed(spent), "cap_status": string(b.Evaluate(spent)),
	})
}

// quotaJSON is the per-account quota view for GET /api/v3/quota (B12):
// limit_known is false when no provider endpoint and no manual limit
// has supplied a limit — then percent is null (never a fake 0%),
// remaining is -1, and the bar must show "limit unknown".
func quotaJSON(s *Server, a *accounts.Account) map[string]any {
	q := s.Engine.Quota.Get(a.ID)
	known := q.Limit > 0
	var percent any
	if known {
		percent = q.Percent()
	}
	var resetAt any
	if !q.ResetAt.IsZero() {
		resetAt = q.ResetAt.Format(time.RFC3339)
	}
	source := "unknown"
	if known {
		if a.ManualQuotaLimit > 0 && a.ManualQuotaLimit == q.Limit {
			source = "manual"
		} else {
			source = "live"
		}
	}
	return map[string]any{
		"account_id":  a.ID,
		"provider_id": a.ProviderID,
		"used":        q.Used,
		"limit":       q.Limit,
		"limit_known": known,
		"remaining":   q.Remaining(),
		"percent":     percent,
		"reset_at":    resetAt,
		"source":      source,
		"warning":     q.WarningMessage(),
		"level":       q.Level().String(),
	}
}

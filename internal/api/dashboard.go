package api

import (
	"context"
	"encoding/json"
	"net/http"
	"sort"
	"time"

	"github.com/21xthSerenade/meguri/internal/app"
	"github.com/21xthSerenade/meguri/internal/budget"
	"github.com/21xthSerenade/meguri/internal/db"
	"github.com/21xthSerenade/meguri/internal/providers"
	"github.com/21xthSerenade/meguri/internal/providers/catalog"
	"github.com/21xthSerenade/meguri/internal/router"
)

// --- dashboard: health ---

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	version := ""
	if s.App != nil {
		version = app.Version
	}
	ids := providers.DefaultRegistry().IDs()
	writeJSON(w, http.StatusOK, map[string]any{
		"status":         "ok",
		"version":        version,
		"uptime":         time.Since(app.StartedAt()).String(),
		"accounts":       len(s.Accounts.All()),
		"providers":      len(catalog.MockupIDs(ids)),
		"registry_total": len(ids),
		"providers_note": "65 mockup providers + anthropic (second Claude auth path) + custom (user-defined)",
	})
}

// --- dashboard: providers ---

func (s *Server) handleProviders(w http.ResponseWriter, r *http.Request) {
	reg := providers.DefaultRegistry()
	built := make(map[string]providers.Provider)
	for _, a := range s.Accounts.All() {
		if a.Provider != nil {
			built[a.ProviderID] = a.Provider
		}
	}
	out := []any{}
	extras := []any{}
	for _, id := range reg.IDs() {
		var p providers.Provider
		var err error
		if b, ok := built[id]; ok {
			p = b
		} else {
			// No account yet: build a keyless instance for metadata
			// and honest health (No key yet).
			p, err = reg.BuildFresh(id, providers.Config{})
			if err != nil {
				row := map[string]any{
					"id":     id,
					"health": string(providers.HealthNotConnected),
					"detail": err.Error(),
					"mockup": !catalog.IsExtraID(id),
				}
				if catalog.IsExtraID(id) {
					extras = append(extras, row)
				} else {
					out = append(out, row)
				}
				continue
			}
		}
		meta := p.Metadata()
		accountCount := len(s.Accounts.ForProvider(id))
		row := map[string]any{
			"id":           meta.ID,
			"name":         meta.Name,
			"tier":         string(meta.Tier),
			"auth":         string(meta.Auth),
			"capabilities": meta.Capabilities,
			"description":  meta.Description,
			"pricing_url":  meta.PricingURL,
			"oauth_url":    meta.OAuthLoginURL,
			// oauth_wired (B09): only the 7 providers with a real
			// wired OAuth flow show an OAuth tab; every other
			// provider is API Key only, so no Sign In button can
			// lead to a guaranteed failure.
			"oauth_wired":     oauthWired(id),
			"disabled":        meta.Disabled,
			"disabled_reason": meta.DisabledReason,
			"risk_warning":    meta.RiskWarning,
			"health":          string(p.Health()),
			"accounts":        accountCount,
			"models":          len(p.Models()),
			"mockup":          !catalog.IsExtraID(id),
		}
		// Advanced values (B05): the provider detail page edits
		// these, so they must come back with the row instead of
		// the UI guessing from an empty field.
		if prow, err := s.Accounts.ProviderRow(r.Context(), id); err == nil {
			row["custom_endpoint"] = prow.CustomEndpoint
			row["custom_headers"] = prow.CustomHeaders
			row["thinking_level"] = prow.ThinkingLevel
		}
		if d := s.dbOrNil(); d != nil {
			if dm, found, err := d.GetSetting(r.Context(), "default_model:"+id); err == nil && found {
				row["default_model"] = dm
			}
		}
		if catalog.IsExtraID(id) {
			// B01: extras are NOT mockup tiles. They live in their
			// own list so the 65 count stays honest: anthropic is
			// a second Claude auth path folded into the Claude
			// tile, custom is user-defined.
			row["extra"] = true
			extras = append(extras, row)
			continue
		}
		out = append(out, row)
	}
	ids := reg.IDs()
	writeJSON(w, http.StatusOK, map[string]any{
		"providers": out,
		"extras":    extras,
		"count": map[string]any{
			"mockup":         len(catalog.MockupIDs(ids)),
			"registry_total": len(ids),
			"extras":         len(extras),
			"note":           "65 mockup providers + anthropic (second Claude auth path, extra) + custom (user-defined, extra)",
		},
	})
}

// --- dashboard: accounts ---

func (s *Server) handleAccounts(w http.ResponseWriter, r *http.Request) {
	out := []any{}
	for _, a := range s.Accounts.All() {
		health := string(providers.HealthNotConnected)
		if a.Provider != nil {
			health = string(a.Provider.Health())
		}
		buildErr := ""
		if a.BuildErr != nil {
			buildErr = a.BuildErr.Error()
		}
		var lastUsed any
		if s.Engine != nil && s.Engine.DB != nil {
			if t, err := s.Engine.DB.LastUsed(r.Context(), a.ID); err == nil && !t.IsZero() {
				lastUsed = t.Format(time.RFC3339)
			}
		}
		out = append(out, map[string]any{
			"id":                 a.ID,
			"provider_id":        a.ProviderID,
			"name":               a.DisplayName(),
			"email":              a.Email,
			"nickname":           a.Nickname,
			"auth_kind":          a.AuthKind,
			"enabled":            a.Enabled,
			"round_robin":        a.RoundRobinOrder,
			"health":             health,
			"build_error":        buildErr,
			"disabled_models":    sortedKeys(a.DisabledModels),
			"default_model":      a.DefaultModel,
			"thinking_level":     a.ThinkingLevel,
			"manual_quota_limit": a.ManualQuotaLimit,
			"last_used":          lastUsed,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"accounts": out})
}

type addAccountRequest struct {
	ID               string `json:"id"`
	ProviderID       string `json:"provider_id"`
	Name             string `json:"name"`
	Email            string `json:"email"`
	Nickname         string `json:"nickname"`
	APIKey           string `json:"api_key"`
	BaseURL          string `json:"base_url"`
	RoundRobinOrder  int    `json:"round_robin_order"`
	DefaultModel     string `json:"default_model"`
	ThinkingLevel    string `json:"thinking_level"`
	ManualQuotaLimit int64  `json:"manual_quota_limit"`
}

func (s *Server) handleAddAccount(w http.ResponseWriter, r *http.Request) {
	var req addAccountRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "invalid JSON body: "+err.Error())
		return
	}
	if req.ID == "" || req.ProviderID == "" {
		writeError(w, http.StatusBadRequest, "invalid_request", "id and provider_id are required")
		return
	}
	if req.APIKey == "" && req.ProviderID != "custom" {
		// B08: only the custom provider (Ollama / LM Studio / own
		// server) may be added without an API key. Every other
		// provider still requires one; OAuth accounts are added
		// from the auth slice.
		writeError(w, http.StatusBadRequest, "invalid_request", "api_key is required (OAuth accounts are added from the auth slice)")
		return
	}
	if req.BaseURL != "" {
		if err := s.Accounts.SetProviderEndpoint(r.Context(), req.ProviderID, req.BaseURL); err != nil {
			writeError(w, http.StatusBadRequest, "invalid_request", "set endpoint: "+err.Error())
			return
		}
	}
	acct, err := s.Accounts.Add(r.Context(), db.ProviderAccount{
		ID:               req.ID,
		ProviderID:       req.ProviderID,
		Name:             req.Name,
		Email:            req.Email,
		Nickname:         req.Nickname,
		RoundRobinOrder:  req.RoundRobinOrder,
		DefaultModel:     req.DefaultModel,
		ThinkingLevel:    req.ThinkingLevel,
		ManualQuotaLimit: req.ManualQuotaLimit,
	}, req.APIKey)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	health := string(providers.HealthNotConnected)
	if acct.Provider != nil {
		health = string(acct.Provider.Health())
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"id":          acct.ID,
		"provider_id": acct.ProviderID,
		"health":      health,
	})
}

func (s *Server) handleDeleteAccount(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if s.Accounts.Get(id) == nil {
		writeError(w, http.StatusNotFound, "not_found", "unknown account "+id)
		return
	}
	if err := s.Accounts.Remove(r.Context(), id); err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"deleted": id})
}

func (s *Server) handleTestAccount(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	acct := s.Accounts.Get(id)
	if acct == nil || acct.Provider == nil {
		writeError(w, http.StatusNotFound, "not_found", "unknown account "+id)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	if err := acct.Provider.Test(ctx); err != nil {
		writeJSON(w, http.StatusOK, map[string]any{
			"id": id, "ok": false,
			"health": string(acct.Provider.Health()),
			"error":  err.Error(),
		})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"id": id, "ok": true,
		"health": string(acct.Provider.Health()),
	})
}

type accountModelRequest struct {
	Model   string `json:"model"`
	Enabled bool   `json:"enabled"`
}

func (s *Server) handleAccountModel(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var req accountModelRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "invalid JSON body: "+err.Error())
		return
	}
	if req.Model == "" {
		writeError(w, http.StatusBadRequest, "invalid_request", "model is required")
		return
	}
	if err := s.Accounts.SetModelEnabled(r.Context(), id, req.Model, req.Enabled); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"id": id, "model": req.Model, "enabled": req.Enabled})
}

// --- dashboard: quota ---

func (s *Server) handleQuota(w http.ResponseWriter, r *http.Request) {
	out := []any{}
	var totalUsed, totalLimit int64
	var knownLimits int
	for _, a := range s.Accounts.All() {
		q := s.Engine.Quota.Get(a.ID)
		totalUsed += q.Used
		if q.Limit > 0 {
			totalLimit += q.Limit
			knownLimits++
		}
		out = append(out, quotaJSON(s, a))
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"accounts":     out,
		"total_used":   totalUsed,
		"total_limit":  totalLimit,
		"known_limits": knownLimits,
		// Honest note (B12): most providers expose no quota API, so
		// a limit is known only from a live fetch (OpenRouter
		// credits aside) or a manual limit. Unknown stays unknown.
		"note": "limit_known=false means the provider reports no quota limit and no manual limit is set; percent is null, never a fake 0%",
	})
}

// --- dashboard: budget ---

func (s *Server) handleBudget(w http.ResponseWriter, r *http.Request) {
	ledger := s.Engine.Ledger
	spent := ledger.Total()
	b := s.Engine.Budget
	resp := map[string]any{
		"spent":            spent,
		"unknown_requests": ledger.TotalUnknown(),
		"breakdown":        ledger.Breakdown(),
		"projected_end":    budget.ProjectedMonthEnd(spent, time.Now()),
		"days_left":        budget.DaysLeft(time.Now()),
	}
	if b != nil {
		resp["monthly_limit"] = b.MonthlyLimit
		resp["currency"] = b.Currency
		resp["remaining"] = b.Remaining(spent)
		resp["percent_used"] = b.PercentUsed(spent)
		resp["cap_status"] = string(b.Evaluate(spent))
		resp["switch_to_free"] = b.ShouldSwitchToFree(spent)
	}
	if s.Engine.FX != nil {
		rate := s.Engine.FX.Latest(r.Context())
		resp["fx"] = map[string]any{
			"usd_idr": rate.USDIDR,
			"usd_jpy": rate.USDJPY,
			"source":  rate.Source,
			"stale":   rate.Stale,
			"fetched": rate.FetchedAt,
		}
	}
	writeJSON(w, http.StatusOK, resp)
}

// --- dashboard: pricing ---

func (s *Server) handlePricing(w http.ResponseWriter, r *http.Request) {
	out := []any{}
	if s.Engine.Pricing != nil {
		for _, id := range providers.DefaultRegistry().IDs() {
			prices, err := s.Engine.Pricing.ListPrices(r.Context(), id)
			if err != nil {
				continue
			}
			models := map[string]any{}
			for modelID, p := range prices {
				models[modelID] = map[string]any{
					"input_per_1m":        p.Input,
					"cached_input_per_1m": p.CachedInput,
					"output_per_1m":       p.Output,
					"known":               p.Known,
					"manual":              p.Manual,
					"source":              p.Source,
					"updated_at":          p.UpdatedAt,
				}
			}
			kind := "none"
			if src, ok := s.Engine.Pricing.Sources()[id]; ok {
				kind = src.Kind()
			}
			out = append(out, map[string]any{"provider_id": id, "source_kind": kind, "models": models})
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"providers": out})
}

func (s *Server) handlePricingRefresh(w http.ResponseWriter, r *http.Request) {
	results := s.Engine.RefreshPrices(r.Context())
	out := []any{}
	for _, res := range results {
		item := map[string]any{
			"provider_id": res.ProviderID,
			"updated":     res.Updated,
			"unknown":     res.Unknown,
			"checked_at":  res.CheckedAt,
		}
		if res.Err != nil {
			item["error"] = res.Err.Error()
		}
		out = append(out, item)
	}
	writeJSON(w, http.StatusOK, map[string]any{"results": out})
}

// --- dashboard: rotation & fallback ---

func (s *Server) handleRotation(w http.ResponseWriter, r *http.Request) {
	sel := s.Engine.Selector
	rr := map[string]any{}
	configs := map[string]any{}
	if sel != nil {
		for id, state := range sel.RR {
			rr[id] = string(state.Mode)
		}
		for id, cfg := range sel.RRConfigs {
			configs[id] = map[string]any{
				"enabled": cfg.Enabled,
				"mode":    string(cfg.Mode),
				"order":   cfg.Order,
			}
		}
		// Providers with no stored config still report the default
		// (enabled, sequential) so the UI can show a real state
		// instead of an absent one.
		for _, a := range s.Accounts.All() {
			if _, ok := configs[a.ProviderID]; !ok {
				configs[a.ProviderID] = map[string]any{
					"enabled": true, "mode": "sequential", "order": []string{},
				}
			}
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"aliases":     selAliases(sel),
		"round_robin": rr,
		"configs":     configs,
		"tier_order":  []string{"Subscription", "Cheap", "Free", "Paid"},
	})
}

func selAliases(sel *router.Selector) map[string][]string {
	if sel == nil || sel.Aliases == nil {
		return map[string][]string{}
	}
	return sel.Aliases
}

// --- dashboard: model sync ---

func (s *Server) handleModelSync(w http.ResponseWriter, r *http.Request) {
	results := s.Engine.SyncModels(r.Context())
	out := []any{}
	for providerID, res := range results {
		item := map[string]any{
			"provider_id": providerID,
			"added":       len(res.Diff.Added),
			"removed":     len(res.Diff.Removed),
			"kept":        len(res.Diff.Kept),
			"from_cache":  res.FromCache,
			"fetched_at":  res.FetchedAt,
		}
		if res.Err != nil {
			item["error"] = res.Err.Error()
		}
		out = append(out, item)
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].(map[string]any)["provider_id"].(string) < out[j].(map[string]any)["provider_id"].(string)
	})
	writeJSON(w, http.StatusOK, map[string]any{"results": out})
}

func sortedKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

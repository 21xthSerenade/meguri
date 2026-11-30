// Per-model usage reporting for the dashboard.
//
// GET /api/model-usage answers three questions the old per-provider
// /api/usage cannot: how many tokens each concrete model used, how
// much of its daily token pool is left, and which models share one
// pool. Pools come from the config (token_pools); providers never report
// remaining quota, so a model with no pool simply has no limit.
//
// The ?range=today|7d|30d parameter (default today) selects which
// days the request/error/token counts cover. Pool limits and remaining
// are always today's — pools are daily budgets, so a 7-day total
// against a daily limit would be meaningless. Cost is estimated from
// the config price table for the same range; a model with no price
// entry has no estimated cost (null, shown as "—").

package server

import (
	"net/http"

	"github.com/21xthSerenade/meguri/internal/config"
)

// modelUsageRow is one model in GET /api/model-usage. Limit and Remaining
// are nil when the model belongs to no token pool; Cost is nil when the
// model has no price entry in the config.
type modelUsageRow struct {
	Provider         string   `json:"provider"`
	Model            string   `json:"model"`
	Requests         int      `json:"requests"`
	Errors           int      `json:"errors"`
	Tokens           int      `json:"tokens"`
	PromptTokens     int      `json:"prompt_tokens"`
	CompletionTokens int      `json:"completion_tokens"`
	Cost             *float64 `json:"cost"`
	Pool             string   `json:"pool,omitempty"`
	Limit            *int     `json:"limit"`
	Remaining        *int     `json:"remaining"`
	SharedWith       []string `json:"shared_with,omitempty"`
}

// providerUsageRow is one provider aggregate in GET /api/model-usage.
// Remaining is the sum of what is left in the pools attributed to this
// provider, or nil when it has no pool with a limit. Limit is the sum
// of those pools' daily limits (nil when there is no pool), so the
// dashboard can draw the provider's remaining bar. Cost is nil when
// none of the provider's models has a price entry.
type providerUsageRow struct {
	Name             string   `json:"name"`
	Requests         int      `json:"requests"`
	Errors           int      `json:"errors"`
	Tokens           int      `json:"tokens"`
	PromptTokens     int      `json:"prompt_tokens"`
	CompletionTokens int      `json:"completion_tokens"`
	Cost             *float64 `json:"cost"`
	Limit            *int     `json:"limit"`
	Remaining        *int     `json:"remaining"`
}

// poolTotals sums, per pool, the tokens used today by all of its models
// (across providers, matched by model id) and attributes each pool to
// the provider of the first of its models that the router serves.
func poolTotals(pools []config.TokenPoolConfig, models []modelUsageRow) (used map[string]int, attributed map[string]string) {
	used = make(map[string]int, len(pools))
	attributed = make(map[string]string, len(pools))
	poolOf := func(model string) *config.TokenPoolConfig {
		for i := range pools {
			for _, m := range pools[i].Models {
				if m == model {
					return &pools[i]
				}
			}
		}
		return nil
	}
	for _, row := range models {
		p := poolOf(row.Model)
		if p == nil {
			continue
		}
		used[p.Name] += row.Tokens
		if _, ok := attributed[p.Name]; !ok {
			attributed[p.Name] = row.Provider
		}
	}
	return used, attributed
}

// estimateCost prices one usage from a config price entry (USD per 1M
// tokens). It reports false when the model has no price entry, so the
// dashboard shows "—" instead of a guessed cost.
func estimateCost(prompt, completion int, price config.PriceConfig, ok bool) (float64, bool) {
	if !ok {
		return 0, false
	}
	return float64(prompt)/1e6*price.Input + float64(completion)/1e6*price.Output, true
}

func (s *Server) handleModelUsage(w http.ResponseWriter, r *http.Request) {
	rng, ok := parseRange(r)
	if !ok {
		writeError(w, http.StatusBadRequest, "invalid_request", "range must be today, 7d or 30d")
		return
	}
	s.cfgMu.Lock()
	pools := make([]config.TokenPoolConfig, len(s.cfg.TokenPools))
	copy(pools, s.cfg.TokenPools)
	cfg := s.cfg
	s.cfgMu.Unlock()

	usage := s.st.ModelUsageRange(rng)
	provUsage := s.st.UsageRange(rng)
	// Pool math always uses today's usage: pools are daily budgets.
	todayUsage := s.st.ModelUsage()

	// One row per model the router serves, in router order — including
	// models with no usage yet, so the Models page can render them.
	rows := make([]modelUsageRow, 0)
	todayRows := make([]modelUsageRow, 0)
	for _, m := range s.rt.Load().Models() {
		row := modelUsageRow{Provider: m.Provider, Model: m.ID}
		if byModel, ok := usage[m.Provider]; ok {
			if u, ok := byModel[m.ID]; ok {
				row.Requests, row.Errors, row.Tokens = u.Requests, u.Errors, u.Tokens
				row.PromptTokens, row.CompletionTokens = u.PromptTokens, u.CompletionTokens
			}
		}
		price, hasPrice := cfg.PriceForModel(m.ID)
		if cost, ok := estimateCost(row.PromptTokens, row.CompletionTokens, price, hasPrice); ok {
			row.Cost = &cost
		}
		rows = append(rows, row)
		todayRow := modelUsageRow{Provider: m.Provider, Model: m.ID}
		if byModel, ok := todayUsage[m.Provider]; ok {
			if u, ok := byModel[m.ID]; ok {
				todayRow.Tokens = u.Tokens
			}
		}
		todayRows = append(todayRows, todayRow)
	}

	poolUsed, poolProvider := poolTotals(pools, todayRows)
	for i := range rows {
		var pool *config.TokenPoolConfig
		for j := range pools {
			for _, m := range pools[j].Models {
				if m == rows[i].Model {
					pool = &pools[j]
					break
				}
			}
			if pool != nil {
				break
			}
		}
		if pool == nil {
			continue
		}
		rows[i].Pool = pool.Name
		limit := pool.Limit
		rows[i].Limit = &limit
		remaining := pool.Limit - poolUsed[pool.Name]
		if remaining < 0 {
			remaining = 0
		}
		rows[i].Remaining = &remaining
		for _, m := range pool.Models {
			if m != rows[i].Model {
				rows[i].SharedWith = append(rows[i].SharedWith, m)
			}
		}
	}

	// Provider aggregates: usage from the store, remaining as the sum of
	// what is left in the pools attributed to the provider.
	provRows := make([]providerUsageRow, 0, len(provUsage))
	seen := make(map[string]bool)
	for _, m := range s.rt.Load().Models() {
		if seen[m.Provider] {
			continue
		}
		seen[m.Provider] = true
		u := provUsage[m.Provider]
		row := providerUsageRow{
			Name: m.Provider, Requests: u.Requests, Errors: u.Errors, Tokens: u.Tokens,
			PromptTokens: u.PromptTokens, CompletionTokens: u.CompletionTokens,
		}
		// Cost is the sum of the provider's models' costs for the range.
		var total float64
		priced := false
		for _, mr := range rows {
			if mr.Provider == m.Provider && mr.Cost != nil {
				total += *mr.Cost
				priced = true
			}
		}
		if priced {
			row.Cost = &total
		}
		totalRemaining := 0
		totalLimit := 0
		hasPool := false
		for name, provider := range poolProvider {
			if provider != m.Provider {
				continue
			}
			for j := range pools {
				if pools[j].Name == name {
					left := pools[j].Limit - poolUsed[name]
					if left < 0 {
						left = 0
					}
					totalRemaining += left
					totalLimit += pools[j].Limit
					hasPool = true
				}
			}
		}
		if hasPool {
			row.Remaining = &totalRemaining
			row.Limit = &totalLimit
		}
		provRows = append(provRows, row)
	}

	// Total estimated cost across all priced models for the range.
	var totalCost float64
	priced := false
	for _, mr := range rows {
		if mr.Cost != nil {
			totalCost += *mr.Cost
			priced = true
		}
	}
	var costOut *float64
	if priced {
		costOut = &totalCost
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"day":              s.st.UsageDay(),
		"range":            rng,
		"reset_in_seconds": int64(s.st.ResetIn().Seconds()),
		"cost":             costOut,
		"models":           rows,
		"providers":        provRows,
	})
}

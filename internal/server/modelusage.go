// Per-model usage reporting for the dashboard.
//
// GET /api/model-usage answers three questions the old per-provider
// /api/usage cannot: how many tokens each concrete model used today,
// how much of its daily token pool is left, and which models share one
// pool. Pools come from the config (token_pools); providers never report
// remaining quota, so a model with no pool simply has no limit.

package server

import (
	"net/http"

	"github.com/21xthSerenade/meguri/internal/config"
)

// modelUsageRow is one model in GET /api/model-usage. Limit and Remaining
// are nil when the model belongs to no token pool.
type modelUsageRow struct {
	Provider   string   `json:"provider"`
	Model      string   `json:"model"`
	Requests   int      `json:"requests"`
	Errors     int      `json:"errors"`
	Tokens     int      `json:"tokens"`
	Pool       string   `json:"pool,omitempty"`
	Limit      *int     `json:"limit"`
	Remaining  *int     `json:"remaining"`
	SharedWith []string `json:"shared_with,omitempty"`
}

// providerUsageRow is one provider aggregate in GET /api/model-usage.
// Remaining is the sum of what is left in the pools attributed to this
// provider, or nil when it has no pool with a limit.
type providerUsageRow struct {
	Name      string `json:"name"`
	Requests  int    `json:"requests"`
	Errors    int    `json:"errors"`
	Tokens    int    `json:"tokens"`
	Remaining *int   `json:"remaining"`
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

func (s *Server) handleModelUsage(w http.ResponseWriter, r *http.Request) {
	s.cfgMu.Lock()
	pools := make([]config.TokenPoolConfig, len(s.cfg.TokenPools))
	copy(pools, s.cfg.TokenPools)
	s.cfgMu.Unlock()

	usage := s.st.ModelUsage()
	provUsage := s.st.Usage()

	// One row per model the router serves, in router order — including
	// models with no usage yet, so the Models page can render them.
	rows := make([]modelUsageRow, 0)
	for _, m := range s.rt.Load().Models() {
		row := modelUsageRow{Provider: m.Provider, Model: m.ID}
		if byModel, ok := usage[m.Provider]; ok {
			if u, ok := byModel[m.ID]; ok {
				row.Requests, row.Errors, row.Tokens = u.Requests, u.Errors, u.Tokens
			}
		}
		rows = append(rows, row)
	}

	poolUsed, poolProvider := poolTotals(pools, rows)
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
		row := providerUsageRow{Name: m.Provider, Requests: u.Requests, Errors: u.Errors, Tokens: u.Tokens}
		total := 0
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
					total += left
					hasPool = true
				}
			}
		}
		if hasPool {
			row.Remaining = &total
		}
		provRows = append(provRows, row)
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"day":       s.st.UsageDay(),
		"models":    rows,
		"providers": provRows,
	})
}

// Selector resolves a model to ordered (account, model)
// candidates: aliases, same-provider first, Smart 3-tier
// fallback. Adapted from 9Router (MIT), adapted to Go for Meguri.
package router

import (
	"sort"

	"github.com/21xthSerenade/meguri/internal/accounts"
	"github.com/21xthSerenade/meguri/internal/budget"
	"github.com/21xthSerenade/meguri/internal/providers"
	"github.com/21xthSerenade/meguri/internal/quota"
)

// Candidate is one (account, model) pair the engine may try, in order.
type Candidate struct {
	Account *accounts.Account
	Model   string
	// Fallback is true when this candidate serves a DIFFERENT model
	// than the one requested (tier-chain fallback).
	Fallback bool
}

// Selector resolves a requested model (or alias) to an ordered list of
// candidates to try. Order rules (GOAL.md):
//
//  1. Aliases (auto/fast/smart) expand to their provider list, in alias
//     order, each provider serving its default model.
//  2. Same-provider first: every enabled account of the provider(s)
//     serving the requested model, in per-provider Round Robin order.
//  3. Tier-chain fallback: when the requested model cannot be served,
//     other providers by tier rank (Subscription -> Cheap -> Free ->
//     Paid), each with its default model.
//  4. Skipped everywhere: disabled accounts, disabled models, accounts
//     whose known quota is used up, and (when the monthly budget cap is
//     hit) every non-free candidate.
type Selector struct {
	// Aliases maps a friendly model name (e.g. "auto") to an ordered
	// list of provider IDs, kept from the v0.2.1 config.
	Aliases map[string][]string
	// RR holds the per-provider Round Robin state.
	RR map[string]*RoundRobin
	// RRConfigs holds the persisted per-provider RR configuration
	// (B10: mode, on/off, order), loaded from the settings KV on
	// startup. Absent = default (enabled, sequential).
	RRConfigs map[string]RRConfig
	// ProviderDefaults holds the per-provider default model (B04),
	// loaded from the settings KV ("default_model:<provider_id>").
	// An account-level default wins over this one.
	ProviderDefaults map[string]string
	// Budget is the monthly cap, nil when no cap is set.
	Budget *budget.Budget
	// Spent returns the known spend so far this month (budget ledger
	// total). Nil means 0.
	Spent func() float64
	// Quota is the live usage tracker, used to skip used-up accounts.
	// Nil means no quota filtering.
	Quota *quota.Tracker
}

// rrConfig returns the persisted RR config for a provider, or the
// default (enabled, sequential) when none was stored.
func (s *Selector) rrConfig(providerID string) RRConfig {
	if cfg, ok := s.RRConfigs[providerID]; ok {
		return cfg
	}
	return DefaultRRConfig(providerID)
}

// SetRRConfig installs a persisted RR config (B10) and (re)creates
// the provider's RoundRobin in that mode, so the mode survives a
// restart instead of resetting to sequential.
func (s *Selector) SetRRConfig(cfg RRConfig) {
	if s.RRConfigs == nil {
		s.RRConfigs = make(map[string]RRConfig)
	}
	if cfg.Mode == "" {
		cfg.Mode = RRSequential
	}
	s.RRConfigs[cfg.ProviderID] = cfg
	if s.RR == nil {
		s.RR = make(map[string]*RoundRobin)
	}
	s.RR[cfg.ProviderID] = NewRoundRobin(cfg.Mode)
}

// orderGroup applies one provider's RR config to its enabled
// accounts: explicit order first, then Round Robin rotation —
// unless RR is switched off, in which case the order is used
// as-is with no rotation.
func (s *Selector) orderGroup(providerID string, group []*accounts.Account) []*accounts.Account {
	cfg := s.rrConfig(providerID)
	if len(cfg.Order) > 0 {
		pos := make(map[string]int, len(cfg.Order))
		for i, id := range cfg.Order {
			pos[id] = i
		}
		ordered := append([]*accounts.Account(nil), group...)
		sort.SliceStable(ordered, func(i, j int) bool {
			pi, oki := pos[ordered[i].ID]
			pj, okj := pos[ordered[j].ID]
			if oki && okj {
				return pi < pj
			}
			return oki && !okj
		})
		group = ordered
	}
	if !cfg.Enabled {
		return group
	}
	return s.rr(providerID).Order(group, s.Quota)
}

// rr returns the Round Robin state for a provider, creating it in
// sequential mode when missing.
func (s *Selector) rr(providerID string) *RoundRobin {
	if s.RR == nil {
		s.RR = make(map[string]*RoundRobin)
	}
	r, ok := s.RR[providerID]
	if !ok {
		r = NewRoundRobin(RRSequential)
		s.RR[providerID] = r
	}
	return r
}

// capHit reports whether the monthly budget cap is reached.
func (s *Selector) capHit() bool {
	if s.Budget == nil || s.Spent == nil {
		return false
	}
	return s.Budget.ShouldSwitchToFree(s.Spent())
}

// quotaUsedUp reports whether an account's known quota is exhausted.
func (s *Selector) quotaUsedUp(accountID string) bool {
	if s.Quota == nil {
		return false
	}
	q := s.Quota.Get(accountID)
	return q.Limit > 0 && q.Used >= q.Limit
}

// isFreeCandidate reports whether a candidate costs nothing at the
// margin: the model itself is free, or the provider tier is Free.
func isFreeCandidate(p providers.Provider, modelID string) bool {
	if p.Tier() == providers.TierFree {
		return true
	}
	if info, ok := FindModel(p, modelID); ok {
		return info.Free
	}
	return false
}

// Resolve returns the ordered candidates for model. An empty result
// means nothing can serve the request (no accounts, everything
// disabled, quota used up, or budget cap with no free candidate).
func (s *Selector) Resolve(model string, accts []*accounts.Account) []Candidate {
	enabled := make([]*accounts.Account, 0, len(accts))
	for _, a := range accts {
		if a.Enabled && a.Provider != nil {
			enabled = append(enabled, a)
		}
	}
	if len(enabled) == 0 {
		return nil
	}
	capHit := s.capHit()

	// 1. Alias expansion.
	if names, ok := s.Aliases[model]; ok {
		return s.resolveAlias(names, enabled, capHit)
	}

	// 2. Same-provider first: providers serving the requested model.
	if out := s.resolveOwners(model, enabled, capHit); len(out) > 0 {
		return out
	}
	// Every owner is unusable (quota/disabled/cap), or there is no
	// owner at all: fall through to the tier chain instead of
	// failing outright.

	// 3. Tier-chain fallback with each provider's default model.
	return s.resolveTierChain(enabled, capHit, model)
}

// resolveOwners returns the ordered candidates serving exactly this
// model (same-provider first, Round Robin inside a provider), or nil
// when no usable owner exists.
func (s *Selector) resolveOwners(model string, enabled []*accounts.Account, capHit bool) []Candidate {
	owners := make([]*accounts.Account, 0)
	for _, a := range enabled {
		if ServesModel(a.Provider, model) {
			owners = append(owners, a)
		}
	}
	if len(owners) == 0 {
		return nil
	}
	ordered := s.orderOwners(owners)
	var out []Candidate
	for _, a := range ordered {
		if !a.ModelEnabled(model) || s.quotaUsedUp(a.ID) {
			continue
		}
		if capHit && !isFreeCandidate(a.Provider, model) {
			continue
		}
		out = append(out, Candidate{Account: a, Model: model})
	}
	return out
}

// ResolveExact returns only the accounts serving exactly this model,
// in order — no alias expansion, no tier-chain fallback. Compare
// uses it so a column is never silently answered by another model:
// a model nobody can serve reports no-candidate in its own column.
func (s *Selector) ResolveExact(model string, accts []*accounts.Account) []Candidate {
	enabled := make([]*accounts.Account, 0, len(accts))
	for _, a := range accts {
		if a.Enabled && a.Provider != nil {
			enabled = append(enabled, a)
		}
	}
	if len(enabled) == 0 {
		return nil
	}
	return s.resolveOwners(model, enabled, s.capHit())
}

func (s *Selector) orderOwners(owners []*accounts.Account) []*accounts.Account {
	// Group by provider, order each group by its Round Robin, then
	// interleave providers by tier rank (cheapest subscription first).
	groups := make(map[string][]*accounts.Account)
	for _, a := range owners {
		groups[a.ProviderID] = append(groups[a.ProviderID], a)
	}
	providerIDs := make([]string, 0, len(groups))
	for id := range groups {
		providerIDs = append(providerIDs, id)
	}
	sort.Slice(providerIDs, func(i, j int) bool {
		pi, pj := groups[providerIDs[i]][0].Provider, groups[providerIDs[j]][0].Provider
		if TierRank(pi.Tier()) != TierRank(pj.Tier()) {
			return TierRank(pi.Tier()) < TierRank(pj.Tier())
		}
		return providerIDs[i] < providerIDs[j]
	})
	var out []*accounts.Account
	for _, id := range providerIDs {
		out = append(out, s.orderGroup(id, groups[id])...)
	}
	return out
}

func (s *Selector) resolveAlias(names []string, enabled []*accounts.Account, capHit bool) []Candidate {
	byProvider := groupByProvider(enabled)
	var out []Candidate
	for _, providerID := range names {
		group, ok := byProvider[providerID]
		if !ok {
			continue
		}
		for _, a := range s.orderGroup(providerID, group) {
			def, ok := s.defaultModelFor(a)
			if !ok || !a.ModelEnabled(def) || s.quotaUsedUp(a.ID) {
				continue
			}
			if capHit && !isFreeCandidate(a.Provider, def) {
				continue
			}
			out = append(out, Candidate{Account: a, Model: def})
		}
	}
	return out
}

func (s *Selector) resolveTierChain(enabled []*accounts.Account, capHit bool, excludeModel string) []Candidate {
	byProvider := groupByProvider(enabled)
	providerIDs := make([]string, 0, len(byProvider))
	for id := range byProvider {
		providerIDs = append(providerIDs, id)
	}
	sort.Slice(providerIDs, func(i, j int) bool {
		pi, pj := byProvider[providerIDs[i]][0].Provider, byProvider[providerIDs[j]][0].Provider
		if TierRank(pi.Tier()) != TierRank(pj.Tier()) {
			return TierRank(pi.Tier()) < TierRank(pj.Tier())
		}
		return providerIDs[i] < providerIDs[j]
	})
	var out []Candidate
	for _, providerID := range providerIDs {
		for _, a := range s.orderGroup(providerID, byProvider[providerID]) {
			def, ok := s.defaultModelFor(a)
			if !ok || !a.ModelEnabled(def) || s.quotaUsedUp(a.ID) {
				continue
			}
			if capHit && !isFreeCandidate(a.Provider, def) {
				continue
			}
			out = append(out, Candidate{Account: a, Model: def, Fallback: def != excludeModel})
		}
	}
	return out
}

func groupByProvider(accts []*accounts.Account) map[string][]*accounts.Account {
	out := make(map[string][]*accounts.Account)
	for _, a := range accts {
		out[a.ProviderID] = append(out[a.ProviderID], a)
	}
	return out
}

// defaultModelFor returns the model a provider serves when the user
// did not name one (B04): the account's stored default model when
// set and still offered and switched on, else the provider-level
// default when set, else the provider's first chat-capable,
// non-deprecated, non-contributor model.
func (s *Selector) defaultModelFor(a *accounts.Account) (string, bool) {
	if a == nil || a.Provider == nil {
		return "", false
	}
	if a.DefaultModel != "" && ServesModel(a.Provider, a.DefaultModel) && a.ModelEnabled(a.DefaultModel) {
		return a.DefaultModel, true
	}
	if def, ok := s.ProviderDefaults[a.ProviderID]; ok && def != "" && ServesModel(a.Provider, def) && a.ModelEnabled(def) {
		return def, true
	}
	return DefaultModel(a.Provider)
}

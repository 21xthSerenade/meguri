// Package router is the v0.3.0 account-aware router.
//
// Adapted from 9Router (MIT), adapted to Go for Meguri: the
// Smart 3-tier fallback, Round Robin and Smart Combos follow
// 9Router's routing model; the quota/budget recording is Meguri's.
//
// It replaces the v0.2.1 provider-only failover (internal/provider +
// the old Router in router.go, kept intact for the v0.2.1 CLI/server)
// with selection over ACCOUNTS: per-provider Round Robin, same-provider
// first, then the Smart 3-tier fallback (Subscription -> Cheap -> Free
// -> Paid), skipping accounts whose quota is used up and forcing free
// models when the monthly budget cap is hit. Every attempt is recorded
// (quota tracker, usage_events in SQLite, budget ledger, metrics) from
// REAL token usage reported by the upstream, never from estimates.
package router

import (
	"github.com/21xthSerenade/meguri/internal/providers"
)

// TierRank orders providers for cross-provider fallback: the Smart
// 3-tier chain from GOAL.md is Subscription -> Cheap -> Free; Paid
// (pay-as-you-go) is tried last because it is the most expensive
// marginal cost. Rank is only used when the requested model cannot be
// served by its own provider at all.
func TierRank(t providers.Tier) int {
	switch t {
	case providers.TierSubscription:
		return 0
	case providers.TierCheap:
		return 1
	case providers.TierFree:
		return 2
	case providers.TierPaid:
		return 3
	default:
		return 4
	}
}

// DefaultModel returns the model a provider serves when the user did
// not name one: the first chat-capable, non-deprecated, non-contributor
// model. Contributor models are never a default (their outputs may be
// used for training).
func DefaultModel(p providers.Provider) (string, bool) {
	for _, m := range p.Models() {
		if m.Deprecated || m.Contributor {
			continue
		}
		for _, c := range m.Capabilities {
			if c == providers.CapChat {
				return m.ID, true
			}
		}
		// Models with no capability list at all are chat models by
		// convention (the static lists only tag non-chat models).
		if len(m.Capabilities) == 0 {
			return m.ID, true
		}
	}
	return "", false
}

// ServesModel reports whether provider p lists modelID as a usable
// (non-deprecated) model.
func ServesModel(p providers.Provider, modelID string) bool {
	for _, m := range p.Models() {
		if m.ID == modelID && !m.Deprecated {
			return true
		}
	}
	return false
}

// FindModel returns the ModelInfo for modelID, if the provider lists it.
func FindModel(p providers.Provider, modelID string) (providers.ModelInfo, bool) {
	for _, m := range p.Models() {
		if m.ID == modelID {
			return m, true
		}
	}
	return providers.ModelInfo{}, false
}

package modelsync

import "github.com/21xthSerenade/meguri/internal/providers"

// Enrich fills in context size, free/paid and capabilities for freshly
// discovered models from the provider's static fallback list (which
// knows its own models). A model the static list does not know keeps
// what the provider reported — unknown context stays 0, never guessed
// — and its free/paid status stays UNKNOWN (FreeKnown=false, B15):
// it is never defaulted to paid (Free=false) just because the static
// list has not caught up with a new free model yet.
func Enrich(fresh, fallback []providers.ModelInfo) []providers.ModelInfo {
	byID := make(map[string]providers.ModelInfo, len(fallback))
	for _, m := range fallback {
		byID[m.ID] = m
	}
	out := make([]providers.ModelInfo, 0, len(fresh))
	for _, m := range fresh {
		if known, ok := byID[m.ID]; ok {
			if m.ContextTokens == 0 {
				m.ContextTokens = known.ContextTokens
			}
			if m.DisplayName == "" {
				m.DisplayName = known.DisplayName
			}
			if m.Description == "" {
				m.Description = known.Description
			}
			if len(m.Capabilities) == 0 {
				m.Capabilities = known.Capabilities
			}
			m.Free = known.Free
			m.FreeKnown = true
			m.Contributor = known.Contributor
		} else {
			// Unknown to the static list: free/paid is unknown.
			// Keep whatever the provider reported as Free only when
			// the provider itself said so (FreeKnown already set by
			// the backend); otherwise mark it unknown.
			if !m.FreeKnown {
				m.Free = false
			}
		}
		out = append(out, m)
	}
	return out
}

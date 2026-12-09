package budget

import (
	"github.com/21xthSerenade/meguri/internal/pricing"
	"github.com/21xthSerenade/meguri/internal/providers"
)

// CostOf computes the real cost of one response: real tokens times the
// live model price. Cached prompt tokens are billed at the cached-input
// price. An UNKNOWN price costs 0 and is reported by CostKnown=false:
// the UI must show the cost as unknown, not as free.
func CostOf(u providers.Usage, p pricing.Price) (cost float64, known bool) {
	if !p.Known {
		return 0, false
	}
	uncached := u.PromptTokens - u.CachedPromptTokens
	if uncached < 0 {
		uncached = 0
	}
	cost = float64(uncached)/1e6*p.Input +
		float64(u.CachedPromptTokens)/1e6*p.CachedInput +
		float64(u.CompletionTokens)/1e6*p.Output
	return cost, true
}

// CostOfTokens is CostOf for raw token counts.
func CostOfTokens(prompt, cachedPrompt, completion int, p pricing.Price) (float64, bool) {
	return CostOf(providers.Usage{
		PromptTokens:       prompt,
		CompletionTokens:   completion,
		CachedPromptTokens: cachedPrompt,
	}, p)
}

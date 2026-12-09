package claudecode

import "github.com/21xthSerenade/meguri/internal/pricing"

// PricingURL is empty: Claude Code is a subscription, not a
// per-token API, so there is no per-token price to sync. Per-token
// cost is UNKNOWN (and not applicable); the subscription itself is
// billed by Anthropic, not by Meguri.
const PricingURL = ""

// PricingSource returns Claude Code's official price source.
func PricingSource() pricing.Source {
	return pricing.NewPageSource("claudecode", PricingURL)
}

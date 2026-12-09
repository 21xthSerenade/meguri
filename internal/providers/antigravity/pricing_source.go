package antigravity

import "github.com/21xthSerenade/meguri/internal/pricing"

// PricingURL is empty: Antigravity is a subscription IDE, not a
// per-token API, and it is disabled. Per-token cost is UNKNOWN.
const PricingURL = ""

// PricingSource returns Antigravity's official price source (none).
func PricingSource() pricing.Source {
	return pricing.NewPageSource("antigravity", PricingURL)
}

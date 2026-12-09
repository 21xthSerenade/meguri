package custom

import "github.com/21xthSerenade/meguri/internal/pricing"

// PricingURL is empty: a custom endpoint's prices are unknown by
// definition (local servers are free, remote ones bill however their
// owner bills). The price is UNKNOWN, never invented.
const PricingURL = ""

// PricingSource returns the custom provider's price source (none known).
func PricingSource() pricing.Source {
	return pricing.NewPageSource("custom", PricingURL)
}

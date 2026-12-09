package muse

import "github.com/21xthSerenade/meguri/internal/pricing"

// PricingURL is empty: no official Muse pricing page has been verified
// for this slice, so the price is UNKNOWN, never invented. The Meta
// Model API root is https://api.meta.ai/v1 (see DefaultBaseURL). When
// an official pricing page or pricing API is confirmed, set PricingURL
// here and the live sync will use it.
const PricingURL = ""

// PricingSource returns Muse's official price source. With no verified
// source it reports that none is known.
func PricingSource() pricing.Source {
	return pricing.NewPageSource("muse", PricingURL)
}

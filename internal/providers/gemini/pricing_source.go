package gemini

import "github.com/21xthSerenade/meguri/internal/pricing"

// PricingURL is Gemini's official pricing page. Prices are fetched live
// from it where a machine-readable source exists; the page itself is a
// human document, so until a pricing API is available the price stays
// UNKNOWN (never invented) — see pricing.PageSource.
const PricingURL = "https://ai.google.dev/gemini-api/docs/pricing"

// PricingSource returns Gemini's official price source.
func PricingSource() pricing.Source {
	return pricing.NewPageSource("gemini", PricingURL)
}

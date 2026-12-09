package groq

import "github.com/21xthSerenade/meguri/internal/pricing"

// PricingURL is Groq's official pricing page. Prices are fetched live
// from it where a machine-readable source exists; the page itself is a
// human document, so until a pricing API is available the price stays
// UNKNOWN (never invented) — see pricing.PageSource.
const PricingURL = "https://groq.com/pricing"

// PricingSource returns Groq's official price source.
func PricingSource() pricing.Source {
	return pricing.NewPageSource("groq", PricingURL)
}

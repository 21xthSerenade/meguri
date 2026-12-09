package pricing

import (
	"context"
	"time"
)

// StaticSource serves prices that are documented in the spec (GOAL.md)
// rather than fetched live, clearly labelled so they are never
// mistaken for a live API fetch (B13/A17). Use it only when the
// spec records an exact price from the provider's own pricing and
// no machine-readable pricing API exists for that provider.
//
// Muse AI (B13): GOAL.md records Meta Model API pricing for
// muse-spark-1.3 as $1.25 input / $0.15 cached input / $4.25 output
// per 1M tokens (recorded 2026-12-08). No official Muse pricing API
// or pricing page was verified, so this is a documented
// manual/default source, not a live fetch: its Source string says so,
// and the dashboard marks it manual. Other Muse models stay UNKNOWN.
type StaticSource struct {
	providerID string
	source     string
	prices     []ModelPrice
}

// NewStaticSource builds a StaticSource. source is the human-readable
// origin label stored with every price (e.g. "manual-default: GOAL.md
// ..."). prices must already carry Known=true.
func NewStaticSource(providerID, source string, prices []ModelPrice) *StaticSource {
	return &StaticSource{providerID: providerID, source: source, prices: prices}
}

func (s *StaticSource) ProviderID() string { return s.providerID }
func (s *StaticSource) Kind() string       { return "manual-default" }
func (s *StaticSource) URL() string        { return s.source }

// Fetch returns the documented prices (no network call).
func (s *StaticSource) Fetch(_ context.Context) ([]ModelPrice, error) {
	now := time.Now()
	out := make([]ModelPrice, 0, len(s.prices))
	for _, mp := range s.prices {
		mp.Price.Source = s.source
		mp.Price.UpdatedAt = now
		mp.Price.Known = true
		mp.Price.Manual = true
		out = append(out, mp)
	}
	return out, nil
}

// MuseDefaultSource returns the documented Muse pricing source
// (muse-spark-1.3 only; every other Muse model stays UNKNOWN).
func MuseDefaultSource() *StaticSource {
	return NewStaticSource("muse",
		"manual-default: GOAL.md (Meta Model API pricing recorded 2026-12-08: muse-spark-1.3 $1.25 input / $0.15 cached / $4.25 output per 1M tokens; not a live fetch)",
		[]ModelPrice{{ModelID: "muse-spark-1.3", Price: Price{Input: 1.25, CachedInput: 0.15, Output: 4.25, Known: true}}})
}

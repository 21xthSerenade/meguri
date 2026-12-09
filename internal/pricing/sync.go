package pricing

import (
	"context"
	"errors"
	"time"
)

// SyncResult reports one pricing sync run.
type SyncResult struct {
	ProviderID string
	// Updated counts models that got a live price.
	Updated int
	// Unknown counts models whose price is still unknown after the run.
	Unknown int
	// CheckedAt is when the official source was consulted.
	CheckedAt time.Time
	// Err is the fetch error, if the source could not be reached at all.
	Err error
}

// Service syncs live prices from official sources into a Store.
type Service struct {
	store   Store
	sources map[string]Source
}

// NewService builds a Service. sources maps provider ID to its official
// price source; a provider with no entry simply has no live prices.
func NewService(store Store, sources ...Source) *Service {
	s := &Service{store: store, sources: make(map[string]Source)}
	for _, src := range sources {
		s.sources[src.ProviderID()] = src
	}
	return s
}

// Sync fetches live prices for one provider and stores them. When the
// source is a human pricing page (no machine-readable price), the run
// records the check and leaves prices UNKNOWN instead of inventing
// numbers. A fetch failure (network, non-2xx) keeps the last stored
// prices untouched and is reported in Result.Err.
func (s *Service) Sync(ctx context.Context, providerID string) SyncResult {
	res := SyncResult{ProviderID: providerID, CheckedAt: time.Now()}
	src, ok := s.sources[providerID]
	if !ok {
		res.Err = errors.New("provider " + providerID + ": no official pricing source registered")
		return res
	}
	prices, err := src.Fetch(ctx)
	if err != nil {
		if errors.Is(err, ErrNoMachineReadablePrice) {
			// Page reachable, no machine price: prices stay unknown,
			// but the check itself is recorded by the caller via
			// CheckedAt. Not an error.
			res.Unknown++
			return res
		}
		res.Err = err
		return res
	}
	for _, mp := range prices {
		if err := s.store.SavePrice(ctx, providerID, mp.ModelID, mp.Price); err != nil {
			res.Err = err
			return res
		}
		res.Updated++
	}
	return res
}

// PriceOf returns the stored price for a model, or an UNKNOWN price
// (never a guess) when nothing is stored.
func (s *Service) PriceOf(ctx context.Context, providerID, modelID string) (Price, error) {
	p, ok, err := s.store.GetPrice(ctx, providerID, modelID)
	if err != nil {
		return Price{}, err
	}
	if !ok {
		src := ""
		if s, ok := s.sources[providerID]; ok {
			src = s.URL()
		}
		return Unknown(src), nil
	}
	return p, nil
}

// ListPrices returns the stored prices for one provider's models
// (dashboard view). Unknown models are simply absent.
func (s *Service) ListPrices(ctx context.Context, providerID string) (map[string]Price, error) {
	return s.store.ListPrices(ctx, providerID)
}

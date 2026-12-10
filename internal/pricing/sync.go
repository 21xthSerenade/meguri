package pricing

import (
	"context"
	"errors"
	"sync"
	"time"
)

// SyncResult reports one pricing sync run.
type SyncResult struct {
	ProviderID string
	// Updated counts models that got a live price.
	Updated int
	// Unknown counts models whose price is still unknown after the run.
	Unknown int
	// Skipped counts models whose price could not be stored (e.g. a
	// database error for that one model). A single bad model no
	// longer aborts the whole provider's sync.
	Skipped int
	// CheckedAt is when the official source was consulted.
	CheckedAt time.Time
	// Err is the fetch error, if the source could not be reached at all.
	Err error
}

// Service syncs live prices from official sources into a Store.
type Service struct {
	store   Store
	sources map[string]Source
	// manual holds user-entered manual price overrides (B13), keyed
	// providerID + "\x00" + modelID. A manual price wins over any
	// fetched price and is never overwritten by a sync.
	manualMu sync.RWMutex
	manual   map[string]Price
}

// NewService builds a Service. sources maps provider ID to its official
// price source; a provider with no entry simply has no live prices.
func NewService(store Store, sources ...Source) *Service {
	s := &Service{store: store, sources: make(map[string]Source), manual: make(map[string]Price)}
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
	var firstSaveErr error
	for _, mp := range prices {
		if _, manual := s.ManualPrice(providerID, mp.ModelID); manual {
			res.Updated++
			continue
		}
		if err := s.store.SavePrice(ctx, providerID, mp.ModelID, mp.Price); err != nil {
			// One model failing to store (bad row, transient DB
			// error) must not throw away the other models' prices.
			// Skip it, count it, and only report an error when
			// nothing at all was stored.
			res.Skipped++
			if firstSaveErr == nil {
				firstSaveErr = err
			}
			continue
		}
		res.Updated++
	}
	if res.Updated == 0 && firstSaveErr != nil {
		res.Err = firstSaveErr
	}
	return res
}

// SetManualPrice stores a user-entered manual price override (B13).
// It is marked manual, wins over fetched prices, and is returned by
// PriceOf/ListPrices.
func (s *Service) SetManualPrice(providerID, modelID string, p Price) {
	p.Known = true
	p.Manual = true
	if p.UpdatedAt.IsZero() {
		p.UpdatedAt = time.Now()
	}
	s.manualMu.Lock()
	s.manual[providerID+"\x00"+modelID] = p
	s.manualMu.Unlock()
}

// ManualPrice returns a manual override, if one is set.
func (s *Service) ManualPrice(providerID, modelID string) (Price, bool) {
	s.manualMu.RLock()
	defer s.manualMu.RUnlock()
	p, ok := s.manual[providerID+"\x00"+modelID]
	return p, ok
}

// Sources returns the registered price sources (for the dashboard,
// so it can show kind/api vs page vs manual-default per provider).
func (s *Service) Sources() map[string]Source {
	out := make(map[string]Source, len(s.sources))
	for id, src := range s.sources {
		out[id] = src
	}
	return out
}

// PriceOf returns the stored price for a model, or an UNKNOWN price
// (never a guess) when nothing is stored.
func (s *Service) PriceOf(ctx context.Context, providerID, modelID string) (Price, error) {
	if p, ok := s.ManualPrice(providerID, modelID); ok {
		return p, nil
	}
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
// (dashboard view). Unknown models are simply absent. Manual
// overrides are merged in (and win over stored fetched prices).
func (s *Service) ListPrices(ctx context.Context, providerID string) (map[string]Price, error) {
	out, err := s.store.ListPrices(ctx, providerID)
	if err != nil {
		return nil, err
	}
	if out == nil {
		out = map[string]Price{}
	}
	s.manualMu.RLock()
	defer s.manualMu.RUnlock()
	for k, p := range s.manual {
		if len(k) > len(providerID)+1 && k[:len(providerID)] == providerID && k[len(providerID)] == '\x00' {
			out[k[len(providerID)+1:]] = p
		}
	}
	return out, nil
}

package modelsync

import (
	"context"
	"time"

	"github.com/21xthSerenade/meguri/internal/providers"
)

// Result reports one model sync run.
type Result struct {
	ProviderID string
	Diff       Diff
	// Models is the list to use after the sync.
	Models []providers.ModelInfo
	// FromCache is true when the fetch failed and the cached/static
	// list is being used instead.
	FromCache bool
	FetchedAt time.Time
	// Err is the fetch error, if the live fetch failed.
	Err error
}

// Service orchestrates model syncs: fetch, diff, enrich, cache.
type Service struct {
	store Store
}

// NewService builds a Service backed by store.
func NewService(store Store) *Service { return &Service{store: store} }

// Sync fetches the provider's current model list, diffs it against the
// cached list, enriches new models from the static fallback list, and
// caches the result. On fetch failure it returns the cached list (or
// the static fallback when nothing is cached) with FromCache=true.
func (s *Service) Sync(ctx context.Context, p ProviderLike, staticFallback []providers.ModelInfo) Result {
	res := Result{ProviderID: p.ID(), FetchedAt: time.Now()}
	cached, hasCache, _ := s.store.GetModels(ctx, p.ID())
	var old []providers.ModelInfo
	if hasCache {
		old = cached.Models
	} else {
		old = staticFallback
	}

	fresh, err := Fetch(ctx, p)
	if err != nil {
		res.Err = err
		res.FromCache = true
		if hasCache {
			res.Models = cached.Models
		} else {
			res.Models = Fallback(staticFallback)
		}
		return res
	}
	fresh = Enrich(fresh, staticFallback)
	res.Diff = DiffModels(old, fresh)
	res.Models = res.Diff.Apply()
	_ = s.store.SaveModels(ctx, p.ID(), CachedList{Models: res.Models, FetchedAt: res.FetchedAt})
	return res
}

// Cached returns the last fetched list for a provider, if any.
func (s *Service) Cached(ctx context.Context, providerID string) (CachedList, bool, error) {
	return s.store.GetModels(ctx, providerID)
}

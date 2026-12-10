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
	// SaveErr is a failure to persist the list that was served
	// (live or fallback). The served list is still returned, but a
	// save failure means the next process start has nothing cached
	// and — worse — the models table stays empty, so pricing upserts
	// for those models fail their FOREIGN KEY check.
	SaveErr error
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
			// No cache yet: persist the static list now, or the
			// models table stays empty forever for this provider
			// (every fetch fails without a key) and every pricing
			// upsert for its models fails its FOREIGN KEY check.
			// The error is reported, never swallowed: a lost save
			// used to hide behind `_ =` here.
			if saveErr := s.store.SaveModels(ctx, p.ID(), CachedList{Models: res.Models, FetchedAt: res.FetchedAt}); saveErr != nil {
				res.SaveErr = saveErr
			}
		}
		return res
	}
	fresh = Enrich(fresh, staticFallback)
	res.Diff = DiffModels(old, fresh)
	res.Models = res.Diff.Apply()
	if saveErr := s.store.SaveModels(ctx, p.ID(), CachedList{Models: res.Models, FetchedAt: res.FetchedAt}); saveErr != nil {
		res.SaveErr = saveErr
	}
	return res
}

// SyncStatic serves a provider's model list without any network
// fetch: the cached list when one exists, otherwise the static
// fallback list, persisted so the models table has rows for it.
// Callers use this for providers that cannot sync live right now
// (no account, no credential, no public API) instead of firing a
// doomed HTTP request and logging another failure.
func (s *Service) SyncStatic(ctx context.Context, providerID string, staticFallback []providers.ModelInfo) Result {
	res := Result{ProviderID: providerID, FromCache: true, FetchedAt: time.Now()}
	cached, hasCache, _ := s.store.GetModels(ctx, providerID)
	if hasCache {
		res.Models = cached.Models
		res.FetchedAt = cached.FetchedAt
		return res
	}
	res.Models = Fallback(staticFallback)
	if err := s.store.SaveModels(ctx, providerID, CachedList{Models: res.Models, FetchedAt: res.FetchedAt}); err != nil {
		res.SaveErr = err
	}
	return res
}

// Cached returns the last fetched list for a provider, if any.
func (s *Service) Cached(ctx context.Context, providerID string) (CachedList, bool, error) {
	return s.store.GetModels(ctx, providerID)
}

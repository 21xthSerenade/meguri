package modelsync_test

import (
	"context"
	"errors"
	"testing"

	"github.com/21xthSerenade/meguri/internal/modelsync"
	"github.com/21xthSerenade/meguri/internal/providers"
)

type fakeProvider struct {
	id     string
	models []providers.ModelInfo
	err    error
}

func (f *fakeProvider) ID() string { return f.id }
func (f *fakeProvider) DiscoverModels(ctx context.Context) ([]providers.ModelInfo, error) {
	return f.models, f.err
}

var staticFallback = []providers.ModelInfo{
	{ID: "m1", DisplayName: "M1", ContextTokens: 1000, Capabilities: []providers.Capability{providers.CapChat}},
	{ID: "m2", DisplayName: "M2", ContextTokens: 2000, Capabilities: []providers.Capability{providers.CapChat}},
}

func TestDiffMarksRemovedDeprecated(t *testing.T) {
	old := []providers.ModelInfo{{ID: "m1"}, {ID: "m2"}}
	fresh := []providers.ModelInfo{{ID: "m1"}, {ID: "m3"}}
	d := modelsync.DiffModels(old, fresh)
	if len(d.Added) != 1 || d.Added[0].ID != "m3" {
		t.Fatalf("added = %v, want [m3]", d.Added)
	}
	if len(d.Removed) != 1 || d.Removed[0].ID != "m2" || !d.Removed[0].Deprecated {
		t.Fatalf("removed = %v, want [m2 deprecated]", d.Removed)
	}
	applied := d.Apply()
	if len(applied) != 3 {
		t.Fatalf("applied = %d models, want 3 (kept + added + deprecated)", len(applied))
	}
}

func TestEnrichFillsContextFromFallback(t *testing.T) {
	fresh := []providers.ModelInfo{{ID: "m1"}, {ID: "brand-new"}}
	out := modelsync.Enrich(fresh, staticFallback)
	if out[0].ContextTokens != 1000 || out[0].DisplayName != "M1" {
		t.Fatalf("enriched m1 = %+v, want context 1000 + name M1", out[0])
	}
	if out[1].ContextTokens != 0 {
		t.Fatalf("unknown model context = %d, want 0 (never guessed)", out[1].ContextTokens)
	}
}

func TestSyncSuccessCachesAndDiffs(t *testing.T) {
	svc := modelsync.NewService(modelsync.NewMemoryStore())
	p := &fakeProvider{id: "p1", models: []providers.ModelInfo{{ID: "m1"}, {ID: "m3"}}}
	res := svc.Sync(context.Background(), p, staticFallback)
	if res.Err != nil {
		t.Fatalf("Sync: %v", res.Err)
	}
	if res.FromCache {
		t.Fatal("successful sync reported FromCache")
	}
	if len(res.Diff.Added) != 1 || res.Diff.Added[0].ID != "m3" {
		t.Fatalf("diff added = %v, want [m3]", res.Diff.Added)
	}
	if len(res.Diff.Removed) != 1 || res.Diff.Removed[0].ID != "m2" {
		t.Fatalf("diff removed = %v, want [m2]", res.Diff.Removed)
	}
	cached, ok, _ := svc.Cached(context.Background(), "p1")
	if !ok || len(cached.Models) != 3 {
		t.Fatalf("cached = %v ok=%v, want 3 models", cached.Models, ok)
	}
}

// A failed sync with no cache yet must persist the static fallback
// list, or the models table stays empty for that provider forever
// (every fetch fails without a key) and pricing upserts for its
// models fail their FOREIGN KEY check.
func TestSyncFailurePersistsStaticWhenNoCache(t *testing.T) {
	svc := modelsync.NewService(modelsync.NewMemoryStore())
	failing := &fakeProvider{id: "p3", err: errors.New("no API key configured")}
	res := svc.Sync(context.Background(), failing, staticFallback)
	if res.Err == nil || !res.FromCache || len(res.Models) != 2 {
		t.Fatalf("res = %+v, want fetch error + static 2 models", res)
	}
	cached, ok, err := svc.Cached(context.Background(), "p3")
	if err != nil || !ok || len(cached.Models) != 2 {
		t.Fatalf("cached = %v ok=%v err=%v, want static 2 models persisted", cached.Models, ok, err)
	}
}

func TestSyncFailureFallsBackToCacheThenStatic(t *testing.T) {
	svc := modelsync.NewService(modelsync.NewMemoryStore())
	failing := &fakeProvider{id: "p2", err: errors.New("network down")}
	res := svc.Sync(context.Background(), failing, staticFallback)
	if res.Err == nil {
		t.Fatal("failing sync reported no error")
	}
	if !res.FromCache || len(res.Models) != 2 {
		t.Fatalf("fallback = %v FromCache=%v, want static 2 models", res.Models, res.FromCache)
	}
	// After a successful sync, a later failure falls back to cache.
	ok := &fakeProvider{id: "p2", models: []providers.ModelInfo{{ID: "m9"}}}
	if res2 := svc.Sync(context.Background(), ok, staticFallback); res2.Err != nil {
		t.Fatalf("second sync: %v", res2.Err)
	}
	res3 := svc.Sync(context.Background(), failing, staticFallback)
	if !res3.FromCache || len(res3.Models) != 3 {
		t.Fatalf("cached fallback = %v, want 3 (m9 + m1/m2 deprecated)", res3.Models)
	}
	if res3.Models[0].ID != "m9" || res3.Models[0].Deprecated {
		t.Fatalf("cached fallback[0] = %+v, want m9 not deprecated", res3.Models[0])
	}
}

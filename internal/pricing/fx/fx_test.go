package fx_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/21xthSerenade/meguri/internal/pricing/fx"
)

func TestFrankfurterFetch(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/latest" {
			t.Errorf("path = %s, want /v1/latest", r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"base":"USD","rates":{"IDR":16000,"JPY":155}}`))
	}))
	defer srv.Close()
	f := fx.NewFrankfurterFetcherWithBaseURL(srv.Client(), srv.URL)
	r, err := f.Fetch(context.Background())
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if r.USDIDR != 16000 || r.USDJPY != 155 || r.Stale {
		t.Fatalf("rate = %+v, want 16000/155 live", r)
	}
}

func TestExchangeRateAPIFetch(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"rates":{"IDR":16100,"JPY":156}}`))
	}))
	defer srv.Close()
	f := fx.NewExchangeRateAPIFetcherWithBaseURL(srv.Client(), srv.URL)
	r, err := f.Fetch(context.Background())
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if r.USDIDR != 16100 || r.USDJPY != 156 {
		t.Fatalf("rate = %+v, want 16100/156", r)
	}
}

type stubFetcher struct {
	rate fx.Rate
	err  error
}

func (s stubFetcher) Fetch(ctx context.Context) (fx.Rate, error) { return s.rate, s.err }
func (s stubFetcher) Source() string                             { return "stub" }

func TestServiceUsesFetcherThenCaches(t *testing.T) {
	store := fx.NewMemoryStore()
	svc := fx.NewService(store, stubFetcher{rate: fx.Rate{USDIDR: 16000, USDJPY: 155, Source: "stub"}})
	r := svc.Latest(context.Background())
	if r.USDIDR != 16000 || r.Stale {
		t.Fatalf("rate = %+v, want 16000 live", r)
	}
	cached, ok := svc.Cached(context.Background())
	if !ok || cached.USDIDR != 16000 {
		t.Fatalf("cached = %+v ok=%v", cached, ok)
	}
}

func TestServiceFallsBackToStaleCacheThenExample(t *testing.T) {
	store := fx.NewMemoryStore()
	failing := stubFetcher{err: context.DeadlineExceeded}
	svc := fx.NewService(store, failing)
	// Nothing cached: example rate, marked stale.
	r := svc.Latest(context.Background())
	if r.USDIDR != fx.ExampleIDR || !r.Stale || r.Source != fx.ExampleSource {
		t.Fatalf("rate = %+v, want stale example rate", r)
	}
	// Cache a rate, then fail: cached rate returned, marked stale.
	_ = store.SaveRate(context.Background(), fx.Rate{USDIDR: 17000, USDJPY: 160, Source: "stub"})
	r2 := svc.Latest(context.Background())
	if r2.USDIDR != 17000 || !r2.Stale {
		t.Fatalf("rate = %+v, want stale cached 17000", r2)
	}
}

func TestExampleRateIsMarkedStale(t *testing.T) {
	if !fx.ExampleRate().Stale {
		t.Fatal("example rate must be marked stale")
	}
}

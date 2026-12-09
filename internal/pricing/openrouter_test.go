package pricing

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestOpenRouterSourceParsesPerTokenPrices(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/models" {
			t.Errorf("path = %s, want /api/v1/models", r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":[
			{"id":"openai/gpt-4o","pricing":{"prompt":"0.0000025","completion":"0.00001"}},
			{"id":"free/model","pricing":{"prompt":"0","completion":"0"}}
		]}`))
	}))
	defer srv.Close()
	src := NewOpenRouterSourceWithClient("openrouter", srv.URL+"/api/v1/models", srv.Client())
	prices, err := src.Fetch(context.Background())
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if len(prices) != 2 {
		t.Fatalf("prices = %d, want 2", len(prices))
	}
	if prices[0].Price.Input != 2.5 || prices[0].Price.Output != 10 {
		t.Fatalf("gpt-4o price = %+v, want input 2.5 / output 10 per 1M", prices[0].Price)
	}
	if !prices[0].Price.Known || prices[0].Price.Source == "" {
		t.Fatalf("price not marked known/sourced: %+v", prices[0].Price)
	}
}

func TestMuseDefaultSourceIsDocumentedManual(t *testing.T) {
	src := MuseDefaultSource()
	if src.Kind() != "manual-default" {
		t.Fatalf("kind = %s, want manual-default", src.Kind())
	}
	prices, err := src.Fetch(context.Background())
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if len(prices) != 1 || prices[0].ModelID != "muse-spark-1.3" {
		t.Fatalf("prices = %+v, want only muse-spark-1.3", prices)
	}
	p := prices[0].Price
	if p.Input != 1.25 || p.CachedInput != 0.15 || p.Output != 4.25 || !p.Manual {
		t.Fatalf("muse price = %+v, want 1.25/0.15/4.25 manual", p)
	}
}

func TestManualPriceWinsOverFetched(t *testing.T) {
	store := NewMemoryStore()
	svc := NewService(store, MuseDefaultSource())
	// Sync stores the documented Muse price.
	if res := svc.Sync(context.Background(), "muse"); res.Updated != 1 {
		t.Fatalf("sync = %+v, want 1 updated", res)
	}
	// A manual override wins and survives a re-sync.
	svc.SetManualPrice("muse", "muse-spark-1.3", Price{Input: 9, Output: 9, Source: "manual override (user-entered, not a live fetch)", UpdatedAt: time.Now()})
	p, err := svc.PriceOf(context.Background(), "muse", "muse-spark-1.3")
	if err != nil {
		t.Fatalf("PriceOf: %v", err)
	}
	if p.Input != 9 || !p.Manual {
		t.Fatalf("price = %+v, want manual 9", p)
	}
	if res := svc.Sync(context.Background(), "muse"); res.Err != nil {
		t.Fatalf("re-sync: %v", res.Err)
	}
	p, _ = svc.PriceOf(context.Background(), "muse", "muse-spark-1.3")
	if p.Input != 9 {
		t.Fatalf("price after re-sync = %+v, want manual 9 to survive", p)
	}
	// Unknown models stay unknown, never $0.
	p, err = svc.PriceOf(context.Background(), "muse", "muse-wonder-1.0")
	if err != nil || p.Known {
		t.Fatalf("unknown model price = %+v (err %v), want Known=false", p, err)
	}
}

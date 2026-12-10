package pricing_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/21xthSerenade/meguri/internal/pricing"
)

func TestJSONSourceFetchesLivePrices(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"models":[{"id":"m1","input":1.25,"cached_input":0.15,"output":4.25}]}`))
	}))
	defer srv.Close()
	src := pricing.NewJSONSourceWithClient("muse", srv.URL, srv.Client())
	prices, err := src.Fetch(context.Background())
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if len(prices) != 1 || !prices[0].Price.Known || prices[0].Price.Input != 1.25 || prices[0].Price.Output != 4.25 {
		t.Fatalf("prices = %+v, want m1 1.25/0.15/4.25 known", prices)
	}
}

func TestPageSourceReportsNoMachinePrice(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`<html><body>$1.25 per 1M tokens</body></html>`))
	}))
	defer srv.Close()
	src := pricing.NewPageSourceWithClient("openai", srv.URL, srv.Client())
	_, err := src.Fetch(context.Background())
	if !errors.Is(err, pricing.ErrNoMachineReadablePrice) {
		t.Fatalf("err = %v, want ErrNoMachineReadablePrice", err)
	}
}

func TestSyncStoresLivePricesAndKeepsUnknownUnknown(t *testing.T) {
	store := pricing.NewMemoryStore()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"models":[{"id":"m1","input":2,"cached_input":0,"output":8}]}`))
	}))
	defer srv.Close()
	svc := pricing.NewService(store, pricing.NewJSONSourceWithClient("p1", srv.URL, srv.Client()))
	res := svc.Sync(context.Background(), "p1")
	if res.Err != nil || res.Updated != 1 {
		t.Fatalf("sync = %+v, want 1 updated", res)
	}
	p, err := svc.PriceOf(context.Background(), "p1", "m1")
	if err != nil || !p.Known || p.Input != 2 {
		t.Fatalf("price = %+v err=%v, want known 2", p, err)
	}
	// Unknown model: UNKNOWN, never a guess.
	p2, err := svc.PriceOf(context.Background(), "p1", "never-seen")
	if err != nil || p2.Known {
		t.Fatalf("unknown model price = %+v err=%v, want unknown", p2, err)
	}
}

func TestSyncPageSourceLeavesPriceUnknown(t *testing.T) {
	store := pricing.NewMemoryStore()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`<html>pricing page</html>`))
	}))
	defer srv.Close()
	svc := pricing.NewService(store, pricing.NewPageSourceWithClient("p2", srv.URL, srv.Client()))
	res := svc.Sync(context.Background(), "p2")
	if res.Err != nil {
		t.Fatalf("page sync err = %v, want nil (page reached, no machine price)", res.Err)
	}
	p, _ := svc.PriceOf(context.Background(), "p2", "m1")
	if p.Known {
		t.Fatal("page-source price reported known, want unknown")
	}
}

// One model failing to store must not throw away the other models'
// prices: the bad model is skipped and counted, the rest are stored.
type failingOneStore struct {
	*pricing.MemoryStore
	bad string
}

func (s *failingOneStore) SavePrice(ctx context.Context, providerID, modelID string, p pricing.Price) error {
	if modelID == s.bad {
		return errors.New("db: upsert pricing: constraint failed")
	}
	return s.MemoryStore.SavePrice(ctx, providerID, modelID, p)
}

func TestSyncSkipsBadModelKeepsOthers(t *testing.T) {
	store := &failingOneStore{MemoryStore: pricing.NewMemoryStore(), bad: "bad-model"}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"models":[{"id":"good-model","input":1,"cached_input":0,"output":2},{"id":"bad-model","input":9,"cached_input":0,"output":9}]}`))
	}))
	defer srv.Close()
	svc := pricing.NewService(store, pricing.NewJSONSourceWithClient("p4", srv.URL, srv.Client()))
	res := svc.Sync(context.Background(), "p4")
	if res.Err != nil || res.Updated != 1 || res.Skipped != 1 {
		t.Fatalf("sync = %+v, want 1 updated, 1 skipped, no error", res)
	}
	p, ok, _ := store.GetPrice(context.Background(), "p4", "good-model")
	if !ok || p.Input != 1 {
		t.Fatalf("good model price = %+v ok=%v, want stored", p, ok)
	}
}

func TestSyncFetchFailureKeepsLastKnown(t *testing.T) {
	store := pricing.NewMemoryStore()
	ctx := context.Background()
	_ = store.SavePrice(ctx, "p3", "m1", pricing.Price{Input: 1, Output: 2, Known: true})
	svc := pricing.NewService(store, pricing.NewJSONSourceWithClient("p3", "http://127.0.0.1:1/nope", http.DefaultClient))
	res := svc.Sync(ctx, "p3")
	if res.Err == nil {
		t.Fatal("unreachable sync reported no error")
	}
	p, ok, _ := store.GetPrice(ctx, "p3", "m1")
	if !ok || p.Input != 1 {
		t.Fatalf("last known price lost: %+v ok=%v", p, ok)
	}
}

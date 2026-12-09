package pricing

import (
	"context"
	"testing"
	"time"

	"github.com/21xthSerenade/meguri/internal/db"
)

func TestSQLiteStoreRoundTrip(t *testing.T) {
	ctx := context.Background()
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	if err := database.CreateProvider(ctx, db.Provider{ID: "openai", Name: "OpenAI", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	if err := database.UpsertModel(ctx, db.Model{ID: "openai:gpt-5", ProviderID: "openai", Name: "gpt-5"}); err != nil {
		t.Fatal(err)
	}
	store, err := NewSQLiteStore(database)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok, err := store.GetPrice(ctx, "openai", "gpt-5"); err != nil || ok {
		t.Fatalf("GetPrice empty: ok=%v err=%v", ok, err)
	}
	p := Price{Input: 1.25, CachedInput: 0.15, Output: 4.25, Known: true, Source: "https://example.test/pricing", UpdatedAt: time.Now()}
	if err := store.SavePrice(ctx, "openai", "gpt-5", p); err != nil {
		t.Fatalf("SavePrice: %v", err)
	}
	got, ok, err := store.GetPrice(ctx, "openai", "gpt-5")
	if err != nil || !ok || got.Input != 1.25 || got.Output != 4.25 || !got.Known {
		t.Fatalf("GetPrice = %+v ok=%v err=%v", got, ok, err)
	}
	list, err := store.ListPrices(ctx, "openai")
	if err != nil || len(list) != 1 {
		t.Fatalf("ListPrices = %v err=%v", list, err)
	}
	// Unknown prices are never stored.
	if err := store.SavePrice(ctx, "openai", "gpt-5", Unknown("x")); err == nil {
		t.Fatal("expected error storing an unknown price")
	}
	if _, err := NewSQLiteStore(nil); err == nil {
		t.Fatal("expected error for nil db")
	}
}

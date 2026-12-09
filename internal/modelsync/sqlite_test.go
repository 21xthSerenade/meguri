package modelsync

import (
	"context"
	"testing"
	"time"

	"github.com/21xthSerenade/meguri/internal/db"
	"github.com/21xthSerenade/meguri/internal/providers"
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
	store, err := NewSQLiteStore(database)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok, err := store.GetModels(ctx, "openai"); err != nil || ok {
		t.Fatalf("GetModels empty: ok=%v err=%v", ok, err)
	}
	list := CachedList{
		Models: []providers.ModelInfo{
			{ID: "gpt-5", DisplayName: "GPT-5", ContextTokens: 400000, Free: false, Capabilities: []providers.Capability{providers.CapChat}},
			{ID: "gpt-5-mini", DisplayName: "GPT-5 mini", ContextTokens: 400000, Free: true},
		},
		FetchedAt: time.Now(),
	}
	if err := store.SaveModels(ctx, "openai", list); err != nil {
		t.Fatalf("SaveModels: %v", err)
	}
	got, ok, err := store.GetModels(ctx, "openai")
	if err != nil || !ok {
		t.Fatalf("GetModels: ok=%v err=%v", ok, err)
	}
	if len(got.Models) != 2 || got.Models[0].ID != "gpt-5" || got.Models[0].ContextTokens != 400000 {
		t.Fatalf("models = %+v", got.Models)
	}
	// Saving a shorter list deletes the removed model.
	list.Models = list.Models[:1]
	if err := store.SaveModels(ctx, "openai", list); err != nil {
		t.Fatal(err)
	}
	got, _, _ = store.GetModels(ctx, "openai")
	if len(got.Models) != 1 || got.Models[0].ID != "gpt-5" {
		t.Fatalf("after delete, models = %+v", got.Models)
	}
	if _, err := NewSQLiteStore(nil); err == nil {
		t.Fatal("expected error for nil db")
	}
}

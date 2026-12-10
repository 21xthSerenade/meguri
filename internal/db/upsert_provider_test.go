package db_test

import (
	"context"
	"testing"

	"github.com/21xthSerenade/meguri/internal/db"
)

// UpsertProvider must insert a new provider row and refresh the
// registration fields of an existing one. Startup seeds the providers
// table through it; without a provider row no model row (and no price
// row) can ever be stored because of the FOREIGN KEY chain.
func TestUpsertProvider(t *testing.T) {
	ctx := context.Background()
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	if err := database.UpsertProvider(ctx, db.Provider{ID: "openai", Name: "OpenAI", Tier: "paid", AuthKind: "api_key", Enabled: true}); err != nil {
		t.Fatalf("insert: %v", err)
	}
	got, err := database.GetProvider(ctx, "openai")
	if err != nil || got.Name != "OpenAI" || got.Tier != "paid" {
		t.Fatalf("get = %+v err=%v, want OpenAI/paid", got, err)
	}
	// Second upsert refreshes the name/tier and keeps the row.
	if err := database.UpsertProvider(ctx, db.Provider{ID: "openai", Name: "OpenAI (renamed)", Tier: "cheap", AuthKind: "api_key", Enabled: true}); err != nil {
		t.Fatalf("update: %v", err)
	}
	got, err = database.GetProvider(ctx, "openai")
	if err != nil || got.Name != "OpenAI (renamed)" || got.Tier != "cheap" {
		t.Fatalf("after update = %+v err=%v", got, err)
	}
	rows, err := database.ListProviders(ctx)
	if err != nil || len(rows) != 1 {
		t.Fatalf("list = %d err=%v, want 1 row", len(rows), err)
	}
	// Empty id/name are rejected, never stored.
	if err := database.UpsertProvider(ctx, db.Provider{ID: "", Name: "x"}); err == nil {
		t.Fatal("empty id accepted")
	}
}

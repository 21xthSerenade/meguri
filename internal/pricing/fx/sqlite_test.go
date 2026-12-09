package fx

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
	store, err := NewSQLiteStore(database)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok, err := store.GetRate(ctx); err != nil || ok {
		t.Fatalf("GetRate empty: ok=%v err=%v", ok, err)
	}
	r := Rate{USDIDR: 15850, USDJPY: 150, FetchedAt: time.Now(), Source: "test"}
	if err := store.SaveRate(ctx, r); err != nil {
		t.Fatalf("SaveRate: %v", err)
	}
	got, ok, err := store.GetRate(ctx)
	if err != nil || !ok || got.USDIDR != 15850 || got.USDJPY != 150 || got.Stale {
		t.Fatalf("GetRate = %+v ok=%v err=%v", got, ok, err)
	}
	if err := store.SaveRate(ctx, Rate{USDIDR: 0, USDJPY: 150}); err == nil {
		t.Fatal("expected error storing a non-positive rate")
	}
	if _, err := NewSQLiteStore(nil); err == nil {
		t.Fatal("expected error for nil db")
	}
}

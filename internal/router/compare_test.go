package router

import (
	"context"
	"testing"

	"github.com/21xthSerenade/meguri/internal/providers"
)

// TestEngineCompare fans one prompt out to two fake providers at
// once and returns one column per model, in request order.
func TestEngineCompare(t *testing.T) {
	beA := &fakeBackend{}
	beB := &fakeBackend{}
	eng, svc, _, _, _ := testSetup(t, map[string]*fakeBackend{"fa": beA, "fb": beB})
	addAccount(t, svc, "a1", "fa")
	addAccount(t, svc, "b1", "fb")

	results := eng.Compare(context.Background(), []string{"m2", "m3"},
		providers.ChatRequest{Messages: []providers.Message{{Role: "user", Content: "hi"}}})
	if len(results) != 2 {
		t.Fatalf("results = %d, want 2", len(results))
	}
	if results[0].Model != "m2" || results[0].Content != "ok from m2" {
		t.Fatalf("column 0 = %+v", results[0])
	}
	if results[0].Provider != "fa" || results[0].AccountID != "a1" {
		t.Fatalf("column 0 provider/account = %q/%q, want fa/a1", results[0].Provider, results[0].AccountID)
	}
	if results[1].Model != "m3" || results[1].Content != "ok from m3" {
		t.Fatalf("column 1 = %+v", results[1])
	}
	if results[1].Provider != "fb" || results[1].AccountID != "b1" {
		t.Fatalf("column 1 provider/account = %q/%q, want fb/b1", results[1].Provider, results[1].AccountID)
	}
	if results[0].Usage.TotalTokens != 15 {
		t.Fatalf("usage = %+v, want 15 total", results[0].Usage)
	}
	// Both backends were actually called (concurrent fan-out, not
	// sequential failover).
	if beA.calls != 1 || beB.calls != 1 {
		t.Fatalf("calls = fa:%d fb:%d, want 1 each", beA.calls, beB.calls)
	}
}

// TestEngineCompareFailureIsPerColumn: a failing model reports its
// error in its own column and never fails the whole comparison.
func TestEngineCompareFailureIsPerColumn(t *testing.T) {
	beA := &fakeBackend{}
	beB := &fakeBackend{failTimes: 100, failErr: &providers.StatusError{StatusCode: 500, Body: "boom"}}
	eng, svc, _, _, _ := testSetup(t, map[string]*fakeBackend{"fa": beA, "fb": beB})
	addAccount(t, svc, "a1", "fa")
	addAccount(t, svc, "b1", "fb")

	results := eng.Compare(context.Background(), []string{"m2", "m3", "nope"},
		providers.ChatRequest{Messages: []providers.Message{{Role: "user", Content: "hi"}}})
	if len(results) != 3 {
		t.Fatalf("results = %d, want 3", len(results))
	}
	if results[0].Error != "" || results[0].Content != "ok from m2" {
		t.Fatalf("column 0 = %+v", results[0])
	}
	if results[1].Error == "" || results[1].Content != "" {
		t.Fatalf("column 1 = %+v, want an error and no content", results[1])
	}
	if results[2].Error == "" {
		t.Fatalf("column 2 = %+v, want a no-candidate error", results[2])
	}
}

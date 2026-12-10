package api

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/21xthSerenade/meguri/internal/db"
)

func TestSearch(t *testing.T) {
	srv, accts := testServer(t)

	// No search account yet: an honest 400 naming what to connect,
	// not a 501 and not a fake success.
	rec := doReq(t, srv, "127.0.0.1:1", "POST", "/v1/search", `{"query":"meguri"}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("no search account = %d, want 400: %s", rec.Code, rec.Body.String())
	}
	if body := decodeBody(t, rec); body["error"].(map[string]any)["code"] != "unsupported_capability" {
		t.Errorf("error = %v, want unsupported_capability", body)
	}

	// Add a search account backed by the fake search backend.
	if _, err := accts.Add(context.Background(), db.ProviderAccount{ID: "a-search", ProviderID: "fakesearch", Name: "Search"}, "sk-test"); err != nil {
		t.Fatal(err)
	}
	rec = doReq(t, srv, "127.0.0.1:1", "POST", "/v1/search", `{"query":"meguri","max_results":3}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("search = %d: %s", rec.Code, rec.Body.String())
	}
	body := decodeBody(t, rec)
	if body["object"] != "search_results" {
		t.Errorf("object = %v, want search_results", body["object"])
	}
	if body["provider"] != "fakesearch" {
		t.Errorf("provider = %v, want fakesearch", body["provider"])
	}
	if body["query"] != "meguri" {
		t.Errorf("query = %v, want meguri", body["query"])
	}
	results, _ := body["results"].([]any)
	if len(results) != 1 {
		t.Fatalf("results = %d, want 1: %v", len(results), body)
	}
	first, _ := results[0].(map[string]any)
	if first["url"] != "https://example.com" || first["title"] != "Example" {
		t.Errorf("first result = %v", first)
	}
	// The backend got the query and the count.
	be := testFakeSearchBackends["fakesearch"]
	if be == nil {
		t.Fatal("fake search backend missing")
	}
	if be.lastSearch.Query != "meguri" || be.lastSearch.MaxResults != 3 {
		t.Errorf("backend got %+v", be.lastSearch)
	}
}

func TestSearchValidation(t *testing.T) {
	srv, accts := testServer(t)
	if _, err := accts.Add(context.Background(), db.ProviderAccount{ID: "a-search", ProviderID: "fakesearch", Name: "Search"}, "sk-test"); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name string
		body string
	}{
		{"empty query", `{"query":"  "}`},
		{"missing query", `{}`},
		{"bad search_type", `{"query":"x","search_type":"news"}`},
		{"invalid JSON", `{bad json`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := doReq(t, srv, "127.0.0.1:1", "POST", "/v1/search", tc.body)
			if rec.Code != http.StatusBadRequest {
				t.Errorf("%s = %d, want 400: %s", tc.name, rec.Code, rec.Body.String())
			}
		})
	}
	// Every documented search_type is accepted.
	for _, st := range []string{"web", "fast", "people"} {
		rec := doReq(t, srv, "127.0.0.1:1", "POST", "/v1/search", `{"query":"x","search_type":"`+st+`"}`)
		if rec.Code != http.StatusOK {
			t.Errorf("search_type %s = %d, want 200: %s", st, rec.Code, rec.Body.String())
		}
	}
}

func TestSearchUpstreamError(t *testing.T) {
	srv, accts := testServer(t)
	if _, err := accts.Add(context.Background(), db.ProviderAccount{ID: "a-search", ProviderID: "fakesearch", Name: "Search"}, "sk-test"); err != nil {
		t.Fatal(err)
	}
	be := testFakeSearchBackends["fakesearch"]
	be.searchErr = errors.New("upstream error: HTTP 401: invalid key")

	rec := doReq(t, srv, "127.0.0.1:1", "POST", "/v1/search", `{"query":"meguri"}`)
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("upstream error = %d, want 502: %s", rec.Code, rec.Body.String())
	}
	if body := decodeBody(t, rec); body["error"].(map[string]any)["code"] != "upstream_error" {
		t.Errorf("error = %v, want upstream_error", body)
	}
}

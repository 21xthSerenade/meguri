package server

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/21xthSerenade/meguri/internal/config"
	"github.com/21xthSerenade/meguri/internal/provider"
	"github.com/21xthSerenade/meguri/internal/router"
	"github.com/21xthSerenade/meguri/internal/store"
	"github.com/21xthSerenade/meguri/internal/ui"
)

// modelUsageServer builds a server with two mock providers and two token
// pools: a shared pool for m-a1 + m-a2 (limit 1000) and a solo pool for
// m-b1 (limit 500). m-a3 has no pool. Every chat through the mock
// upstream reports 7 total tokens.
func modelUsageServer(t *testing.T) *httptest.Server {
	t.Helper()
	upstream := mockUpstream(t)
	t.Cleanup(upstream.Close)

	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "meguri.yaml")
	cfgYAML := fmt.Sprintf(`version: 1
listen: ":18081"
providers:
  - name: mock-a
    type: openai
    base_url: %s
    keys: [sk-test-key-1234]
    models: [m-a1, m-a2, m-a3]
  - name: mock-b
    type: openai
    base_url: %s
    keys: [sk-test-key-5678]
    models: [m-b1]
token_pools:
  - name: shared-a
    limit: 1000
    models: [m-a1, m-a2]
  - name: solo-b
    limit: 500
    models: [m-b1]
router:
  order: [mock-a, mock-b]
  aliases:
    auto: [mock-a, mock-b]
`, upstream.URL, upstream.URL)
	if err := os.WriteFile(cfgPath, []byte(cfgYAML), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.New(filepath.Join(dir, "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	pa := provider.NewOpenAI("mock-a", cfg.Providers[0].BaseURL, cfg.Providers[0].Keys, cfg.Providers[0].Models)
	pb := provider.NewOpenAI("mock-b", cfg.Providers[1].BaseURL, cfg.Providers[1].Keys, cfg.Providers[1].Models)
	rt := router.New([]provider.Provider{pa, pb}, cfg.Router.Order, cfg.Router.Aliases)
	rt.OnAttempt = func(a router.Attempt) { st.Record(a, 0) }
	srv := New(rt, st, cfg, cfgPath, func(*config.Config) error { return nil }, ui.FS)
	return httptest.NewServer(srv.Handler())
}

func TestModelUsageEndpoint(t *testing.T) {
	srv := modelUsageServer(t)
	defer srv.Close()

	// m-a1 and m-a2 share pool shared-a (7 tokens each); m-b1 is solo.
	for _, model := range []string{"m-a1", "m-a2", "m-b1"} {
		status, raw := postJSON(t, srv.URL+"/v1/chat/completions",
			fmt.Sprintf(`{"model":%q,"messages":[{"role":"user","content":"hi"}]}`, model))
		if status != 200 {
			t.Fatalf("chat %s: status = %d, body = %s", model, status, raw)
		}
	}

	resp, err := http.Get(srv.URL + "/api/model-usage")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if strings.Contains(string(body), "sk-test-key") {
		t.Fatalf("model-usage leaks keys: %s", body)
	}
	var out struct {
		Day    string `json:"day"`
		Models []struct {
			Provider   string   `json:"provider"`
			Model      string   `json:"model"`
			Requests   int      `json:"requests"`
			Tokens     int      `json:"tokens"`
			Pool       string   `json:"pool"`
			Limit      *int     `json:"limit"`
			Remaining  *int     `json:"remaining"`
			SharedWith []string `json:"shared_with"`
		} `json:"models"`
		Providers []struct {
			Name      string `json:"name"`
			Requests  int    `json:"requests"`
			Tokens    int    `json:"tokens"`
			Remaining *int   `json:"remaining"`
		} `json:"providers"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		t.Fatalf("decode: %v (body %s)", err, body)
	}
	if out.Day == "" {
		t.Fatalf("day missing: %s", body)
	}
	byModel := make(map[string]int)
	for i, m := range out.Models {
		byModel[m.Model] = i
	}
	// Shared pool: 7 + 7 used of 1000 → 986 remaining for both models.
	for _, name := range []string{"m-a1", "m-a2"} {
		m := out.Models[byModel[name]]
		if m.Requests != 1 || m.Tokens != 7 {
			t.Fatalf("%s: requests/tokens = %d/%d", name, m.Requests, m.Tokens)
		}
		if m.Pool != "shared-a" || m.Limit == nil || *m.Limit != 1000 || m.Remaining == nil || *m.Remaining != 986 {
			t.Fatalf("%s: pool/limit/remaining = %q/%v/%v", name, m.Pool, m.Limit, m.Remaining)
		}
		if len(m.SharedWith) != 1 {
			t.Fatalf("%s: shared_with = %v, want the other pool member", name, m.SharedWith)
		}
	}
	// Solo pool: 7 of 500 → 493 remaining, no sharing.
	b1 := out.Models[byModel["m-b1"]]
	if b1.Pool != "solo-b" || b1.Limit == nil || *b1.Limit != 500 || b1.Remaining == nil || *b1.Remaining != 493 {
		t.Fatalf("m-b1: pool/limit/remaining = %q/%v/%v", b1.Pool, b1.Limit, b1.Remaining)
	}
	if len(b1.SharedWith) != 0 {
		t.Fatalf("m-b1: shared_with = %v, want none", b1.SharedWith)
	}
	// No pool: usage tracked, no limit, no remaining.
	a3 := out.Models[byModel["m-a3"]]
	if a3.Requests != 0 || a3.Tokens != 0 || a3.Limit != nil || a3.Remaining != nil || a3.Pool != "" {
		t.Fatalf("m-a3 (no pool): %+v", a3)
	}
	// Provider aggregates: mock-a has shared-a (986 left), mock-b solo-b (493).
	byProv := make(map[string]int)
	for i, p := range out.Providers {
		byProv[p.Name] = i
	}
	pa := out.Providers[byProv["mock-a"]]
	if pa.Requests != 2 || pa.Tokens != 14 || pa.Remaining == nil || *pa.Remaining != 986 {
		t.Fatalf("mock-a: %+v", pa)
	}
	pb := out.Providers[byProv["mock-b"]]
	if pb.Requests != 1 || pb.Tokens != 7 || pb.Remaining == nil || *pb.Remaining != 493 {
		t.Fatalf("mock-b: %+v", pb)
	}
}

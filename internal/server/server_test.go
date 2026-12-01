package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/21xthSerenade/meguri/internal/config"
	"github.com/21xthSerenade/meguri/internal/provider"
	"github.com/21xthSerenade/meguri/internal/router"
	"github.com/21xthSerenade/meguri/internal/store"
	"github.com/21xthSerenade/meguri/internal/ui"
)

func mockUpstream(t *testing.T) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body["stream"] == true {
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{\"content\":\"hel\"}}]}\n\n"))
			_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{\"content\":\"lo\"}}]}\n\n"))
			_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n"))
			_, _ = w.Write([]byte("data: [DONE]\n\n"))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		// Echo the requested model back, like a real upstream does.
		model, _ := body["model"].(string)
		if model == "" {
			model = "mock-model"
		}
		_, _ = w.Write([]byte(fmt.Sprintf(`{"model":%q,"choices":[{"message":{"content":"hello from mock"}}],"usage":{"prompt_tokens":3,"completion_tokens":4,"total_tokens":7}}`, model)))
	}))
}

func testServer(t *testing.T) (*httptest.Server, string) {
	t.Helper()
	upstream := mockUpstream(t)
	t.Cleanup(upstream.Close)

	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "meguri.yaml")
	cfgYAML := fmt.Sprintf(`version: 1
listen: ":18080"
providers:
  - name: mock
    type: openai
    base_url: %s
    keys: [sk-test-key-1234]
    models: [mock-model]
router:
  order: [mock]
  aliases:
    auto: [mock]
`, upstream.URL)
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
	p := provider.NewOpenAI("mock", cfg.Providers[0].BaseURL, cfg.Providers[0].Keys, cfg.Providers[0].Models)
	rt := router.New([]provider.Provider{p}, cfg.Router.Order, cfg.Router.Aliases)
	rt.OnAttempt = func(a router.Attempt) { st.Record(a) }
	srv := New(rt, st, cfg, cfgPath, func(*config.Config) error { return nil }, ui.FS)
	return httptest.NewServer(srv.Handler()), cfgPath
}

func postJSON(t *testing.T, url, body string) (int, []byte) {
	t.Helper()
	resp, err := http.Post(url, "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, raw
}

func TestModelsEndpoint(t *testing.T) {
	srv, _ := testServer(t)
	defer srv.Close()
	resp, err := http.Get(srv.URL + "/v1/models")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out struct {
		Data []struct {
			ID      string `json:"id"`
			OwnedBy string `json:"owned_by"`
		} `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatal(err)
	}
	if len(out.Data) != 1 || out.Data[0].ID != "mock-model" || out.Data[0].OwnedBy != "mock" {
		t.Fatalf("models = %+v", out)
	}
}

func TestChatEndpoint(t *testing.T) {
	srv, _ := testServer(t)
	defer srv.Close()
	status, raw := postJSON(t, srv.URL+"/v1/chat/completions",
		`{"model":"mock-model","messages":[{"role":"user","content":"hi"}]}`)
	if status != 200 {
		t.Fatalf("status = %d, body = %s", status, raw)
	}
	var out struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	if out.Choices[0].Message.Content != "hello from mock" {
		t.Fatalf("content = %+v", out)
	}
}

func TestChatStreamEndpoint(t *testing.T) {
	srv, _ := testServer(t)
	defer srv.Close()
	status, raw := postJSON(t, srv.URL+"/v1/chat/completions",
		`{"model":"auto","stream":true,"messages":[{"role":"user","content":"hi"}]}`)
	if status != 200 {
		t.Fatalf("status = %d, body = %s", status, raw)
	}
	if !strings.Contains(string(raw), "hel") || !strings.Contains(string(raw), "data: [DONE]") {
		t.Fatalf("stream body = %s", raw)
	}
}

func TestChatUnknownModel404(t *testing.T) {
	srv, _ := testServer(t)
	defer srv.Close()
	status, _ := postJSON(t, srv.URL+"/v1/chat/completions",
		`{"model":"nope","messages":[{"role":"user","content":"hi"}]}`)
	if status != 404 {
		t.Fatalf("status = %d, want 404", status)
	}
}

func TestChatBadJSON400(t *testing.T) {
	srv, _ := testServer(t)
	defer srv.Close()
	status, _ := postJSON(t, srv.URL+"/v1/chat/completions", `{oops`)
	if status != 400 {
		t.Fatalf("status = %d, want 400", status)
	}
}

func TestDashboardServesAndHidesKeys(t *testing.T) {
	srv, _ := testServer(t)
	defer srv.Close()
	resp, err := http.Get(srv.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 || !strings.Contains(string(body), "Meguri") {
		t.Fatalf("dashboard status = %d", resp.StatusCode)
	}
	if strings.Contains(string(body), "sk-test-key-1234") {
		t.Fatalf("dashboard leaks full key")
	}
	resp, err = http.Get(srv.URL + "/api/providers")
	if err != nil {
		t.Fatal(err)
	}
	body, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	if strings.Contains(string(body), "sk-test-key-1234") {
		t.Fatalf("providers API leaks full key: %s", body)
	}
	if !strings.Contains(string(body), "mock-model") {
		t.Fatalf("providers API missing model: %s", body)
	}
}

// TestKeysRemoveLast covers v0.2.1: removing the last key of a
// provider is allowed — the provider becomes dormant (no keys) and the
// config still loads.
func TestKeysRemoveLast(t *testing.T) {
	srv, cfgPath := testServer(t)
	defer srv.Close()

	req, _ := http.NewRequest(http.MethodDelete, srv.URL+"/api/keys",
		bytes.NewReader([]byte(`{"provider":"mock","index":0}`)))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("remove last key status = %d", resp.StatusCode)
	}
	cfg, err := config.Load(cfgPath)
	if err != nil {
		t.Fatalf("config no longer loads after removing the last key: %v", err)
	}
	if len(cfg.Providers[0].Keys) != 0 {
		t.Fatalf("keys after remove = %v, want none", cfg.Providers[0].Keys)
	}
	// The dashboard still answers, and the provider reports no keys.
	resp, err = http.Get(srv.URL + "/api/providers")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("providers status = %d", resp.StatusCode)
	}
	if !strings.Contains(string(body), `"keys":0`) {
		t.Fatalf("providers API does not report 0 keys: %s", body)
	}
}

func TestKeysAddRemove(t *testing.T) {
	srv, cfgPath := testServer(t)
	defer srv.Close()

	status, _ := postJSON(t, srv.URL+"/api/keys", `{"provider":"mock","key":"sk-second-key"}`)
	if status != 200 {
		t.Fatalf("add key status = %d", status)
	}
	cfg, err := config.Load(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Providers[0].Keys) != 2 {
		t.Fatalf("keys = %v", cfg.Providers[0].Keys)
	}

	req, _ := http.NewRequest(http.MethodDelete, srv.URL+"/api/keys",
		bytes.NewReader([]byte(`{"provider":"mock","index":1}`)))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("remove key status = %d", resp.StatusCode)
	}
	cfg, err = config.Load(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Providers[0].Keys) != 1 || cfg.Providers[0].Keys[0] != "sk-test-key-1234" {
		t.Fatalf("keys after remove = %v", cfg.Providers[0].Keys)
	}
}

// TestKeysAddRemoveWithRealReload covers the production reload path:
// main.go's reload closure swaps the config through SetConfig, which
// takes the same mutex mutateConfig holds. Holding the lock across
// reload deadlocked the server on the first key add (found live in the
// v4 verification: /api/providers hung forever after one add, while
// /v1/models kept answering). The HTTP client timeout turns a
// deadlock into a test failure instead of a hung test run.
func TestKeysAddRemoveWithRealReload(t *testing.T) {
	upstream := mockUpstream(t)
	t.Cleanup(upstream.Close)

	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "meguri.yaml")
	cfgYAML := fmt.Sprintf(`version: 1
listen: ":18080"
providers:
  - name: mock
    type: openai
    base_url: %s
    keys: [sk-test-key-1234]
    models: [mock-model]
router:
  order: [mock]
  aliases:
    auto: [mock]
`, upstream.URL)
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
	p := provider.NewOpenAI("mock", cfg.Providers[0].BaseURL, cfg.Providers[0].Keys, cfg.Providers[0].Models)
	rt := router.New([]provider.Provider{p}, cfg.Router.Order, cfg.Router.Aliases)
	rt.OnAttempt = func(a router.Attempt) { st.Record(a) }
	var srv *Server
	srv = New(rt, st, cfg, cfgPath, func(newCfg *config.Config) error {
		srv.SetConfig(newCfg)
		return nil
	}, ui.FS)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	client := &http.Client{Timeout: 5 * time.Second}
	postKeys := func(body string) int {
		t.Helper()
		resp, err := client.Post(ts.URL+"/api/keys", "application/json", strings.NewReader(body))
		if err != nil {
			t.Fatalf("POST /api/keys: %v", err)
		}
		defer resp.Body.Close()
		_, _ = io.ReadAll(resp.Body)
		return resp.StatusCode
	}
	if status := postKeys(`{"provider":"mock","key":"sk-second-key"}`); status != 200 {
		t.Fatalf("add key status = %d", status)
	}
	if cfg, err := config.Load(cfgPath); err != nil || len(cfg.Providers[0].Keys) != 2 {
		t.Fatalf("keys after add = %v, err = %v", cfg.Providers[0].Keys, err)
	}
	// A following /api/providers call must answer, not hang on the mutex.
	resp, err := client.Get(ts.URL + "/api/providers")
	if err != nil {
		t.Fatalf("GET /api/providers after add: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("providers status = %d", resp.StatusCode)
	}

	req, _ := http.NewRequest(http.MethodDelete, ts.URL+"/api/keys",
		strings.NewReader(`{"provider":"mock","index":1}`))
	resp, err = client.Do(req)
	if err != nil {
		t.Fatalf("DELETE /api/keys: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("remove key status = %d", resp.StatusCode)
	}
	if cfg, err := config.Load(cfgPath); err != nil || len(cfg.Providers[0].Keys) != 1 {
		t.Fatalf("keys after remove = %v, err = %v", cfg.Providers[0].Keys, err)
	}
}

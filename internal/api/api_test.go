package api

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/21xthSerenade/meguri/internal/accounts"
	"github.com/21xthSerenade/meguri/internal/app"
	"github.com/21xthSerenade/meguri/internal/budget"
	"github.com/21xthSerenade/meguri/internal/crypto"
	"github.com/21xthSerenade/meguri/internal/db"
	"github.com/21xthSerenade/meguri/internal/observability"
	"github.com/21xthSerenade/meguri/internal/providers"
	"github.com/21xthSerenade/meguri/internal/quota"
	"github.com/21xthSerenade/meguri/internal/router"
)

type fakeBackend struct{}

func (f *fakeBackend) Chat(ctx context.Context, req providers.ChatRequest) (providers.ChatResponse, error) {
	return providers.ChatResponse{
		Model:    req.Model,
		Content:  "ok from " + req.Model,
		Usage:    providers.Usage{PromptTokens: 10, CompletionTokens: 5, TotalTokens: 15},
		Provider: "fake",
	}, nil
}
func (f *fakeBackend) ChatStream(ctx context.Context, req providers.ChatRequest, fn func(providers.StreamChunk) error) error {
	if err := fn(providers.StreamChunk{Content: "hello "}); err != nil {
		return err
	}
	return fn(providers.StreamChunk{Content: "world", Done: true, Usage: &providers.Usage{PromptTokens: 10, CompletionTokens: 5, TotalTokens: 15}, Model: req.Model})
}
func (f *fakeBackend) DiscoverModels(ctx context.Context) ([]providers.ModelInfo, error) {
	return []providers.ModelInfo{{ID: "m1", Capabilities: []providers.Capability{providers.CapChat}}}, nil
}
func (f *fakeBackend) Test(ctx context.Context) error { return nil }
func (f *fakeBackend) HasCredential() bool            { return true }

func testServer(t *testing.T) (*Server, *accounts.Service) {
	t.Helper()
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })

	reg := providers.NewRegistry()
	meta := providers.Metadata{ID: "fake", Name: "Fake", Tier: providers.TierFree, Auth: providers.AuthAPIKey, Capabilities: []providers.Capability{providers.CapChat}}
	models := []providers.ModelInfo{{ID: "m1", Capabilities: []providers.Capability{providers.CapChat}}}
	if err := reg.Register("fake", func(cfg providers.Config) (providers.Provider, error) {
		return providers.NewBase(meta, models, &fakeBackend{}), nil
	}); err != nil {
		t.Fatal(err)
	}
	key := make([]byte, crypto.DeviceKeySize)
	svc, err := accounts.New(database, reg, key)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Add(context.Background(), db.ProviderAccount{ID: "a1", ProviderID: "fake", Name: "Test"}, "sk-test"); err != nil {
		t.Fatal(err)
	}
	tracker := quota.NewTracker()
	ledger := budget.NewLedger()
	sel := &router.Selector{Aliases: map[string][]string{"auto": {"fake"}}, Quota: tracker}
	logger := observability.NewLogger(io.Discard, observability.LevelError)
	eng, err := router.NewEngine(svc, tracker, ledger, sel, logger)
	if err != nil {
		t.Fatal(err)
	}
	eng.DB = database
	sel.Spent = func() float64 { return ledger.Total() }
	srv, err := NewServer(eng, svc, &app.App{}, logger)
	if err != nil {
		t.Fatal(err)
	}
	return srv, svc
}

func doReq(t *testing.T, srv *Server, remote, method, path string, body string) *httptest.ResponseRecorder {
	t.Helper()
	var rd io.Reader
	if body != "" {
		rd = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, path, rd)
	req.RemoteAddr = remote
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	return rec
}

func TestLocalhostOnlyMiddleware(t *testing.T) {
	srv, _ := testServer(t)
	rec := doReq(t, srv, "192.168.1.5:1234", "GET", "/api/v3/health", "")
	if rec.Code != http.StatusForbidden {
		t.Fatalf("non-localhost status = %d, want 403", rec.Code)
	}
	rec = doReq(t, srv, "127.0.0.1:1234", "GET", "/api/v3/health", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("localhost status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	rec = doReq(t, srv, "[::1]:1234", "GET", "/api/v3/health", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("::1 status = %d, want 200", rec.Code)
	}
}

func TestChatCompletions(t *testing.T) {
	srv, _ := testServer(t)
	rec := doReq(t, srv, "127.0.0.1:1", "POST", "/v1/chat/completions",
		`{"model":"m1","messages":[{"role":"user","content":"hi"}]}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	var body map[string]any
	if err := json.NewDecoder(rec.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}
	choices := body["choices"].([]any)
	msg := choices[0].(map[string]any)["message"].(map[string]any)
	if msg["content"] != "ok from m1" {
		t.Fatalf("content = %v", msg["content"])
	}
	usage := body["usage"].(map[string]any)
	if usage["total_tokens"].(float64) != 15 {
		t.Fatalf("total_tokens = %v, want 15", usage["total_tokens"])
	}
	meguri := body["meguri"].(map[string]any)
	if meguri["provider"] != "fake" {
		t.Fatalf("provider = %v, want fake", meguri["provider"])
	}
}

func TestChatCompletionsStream(t *testing.T) {
	srv, _ := testServer(t)
	rec := doReq(t, srv, "127.0.0.1:1", "POST", "/v1/chat/completions",
		`{"model":"m1","stream":true,"messages":[{"role":"user","content":"hi"}]}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/event-stream") {
		t.Fatalf("content-type = %q, want text/event-stream", ct)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "hello ") || !strings.Contains(body, "data: [DONE]") {
		t.Fatalf("stream body missing chunks/DONE: %q", body)
	}
}

func TestResponsesAndModels(t *testing.T) {
	srv, _ := testServer(t)
	rec := doReq(t, srv, "127.0.0.1:1", "POST", "/v1/responses", `{"model":"m1","input":"hello?"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("responses status = %d: %s", rec.Code, rec.Body.String())
	}
	var resp map[string]any
	if err := json.NewDecoder(rec.Body).Decode(&resp); err != nil {
		t.Fatal(err)
	}
	if resp["object"] != "response" {
		t.Fatalf("object = %v", resp["object"])
	}

	rec = doReq(t, srv, "127.0.0.1:1", "GET", "/v1/models", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("models status = %d", rec.Code)
	}
	var models map[string]any
	if err := json.NewDecoder(rec.Body).Decode(&models); err != nil {
		t.Fatal(err)
	}
	data := models["data"].([]any)
	if len(data) == 0 || data[0].(map[string]any)["id"] != "m1" {
		t.Fatalf("models data = %v", data)
	}
}

func TestUnsupportedCapabilityHonest(t *testing.T) {
	srv, _ := testServer(t)
	// Fake provider only offers chat, so embeddings must say so.
	rec := doReq(t, srv, "127.0.0.1:1", "POST", "/v1/embeddings", `{"model":"m1","input":"x"}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("embeddings status = %d, want 400: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "unsupported_capability") {
		t.Fatalf("body = %s", rec.Body.String())
	}
}

func TestDashboardAccountsCRUD(t *testing.T) {
	srv, svc := testServer(t)
	rec := doReq(t, srv, "127.0.0.1:1", "GET", "/api/v3/accounts", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("accounts status = %d", rec.Code)
	}
	var list map[string]any
	if err := json.NewDecoder(rec.Body).Decode(&list); err != nil {
		t.Fatal(err)
	}
	if len(list["accounts"].([]any)) != 1 {
		t.Fatalf("accounts = %v", list["accounts"])
	}

	rec = doReq(t, srv, "127.0.0.1:1", "POST", "/api/v3/accounts",
		`{"id":"a2","provider_id":"fake","name":"Second","api_key":"sk-second"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("add status = %d: %s", rec.Code, rec.Body.String())
	}
	if svc.Get("a2") == nil {
		t.Fatal("a2 not in service after add")
	}
	rec = doReq(t, srv, "127.0.0.1:1", "POST", "/api/v3/accounts/a2/test", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("test status = %d: %s", rec.Code, rec.Body.String())
	}
	var testRes map[string]any
	if err := json.NewDecoder(rec.Body).Decode(&testRes); err != nil {
		t.Fatal(err)
	}
	if testRes["ok"] != true {
		t.Fatalf("test ok = %v", testRes["ok"])
	}
	rec = doReq(t, srv, "127.0.0.1:1", "DELETE", "/api/v3/accounts/a2", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("delete status = %d", rec.Code)
	}
	if svc.Get("a2") != nil {
		t.Fatal("a2 still present after delete")
	}
}

func TestDashboardQuotaBudgetProviders(t *testing.T) {
	srv, _ := testServer(t)
	// One chat first so quota has real usage.
	rec := doReq(t, srv, "127.0.0.1:1", "POST", "/v1/chat/completions",
		`{"model":"m1","messages":[{"role":"user","content":"hi"}]}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("chat status = %d", rec.Code)
	}
	for _, path := range []string{"/api/v3/quota", "/api/v3/budget", "/api/v3/providers", "/api/v3/rotation", "/api/v3/pricing"} {
		rec = doReq(t, srv, "127.0.0.1:1", "GET", path, "")
		if rec.Code != http.StatusOK {
			t.Fatalf("%s status = %d: %s", path, rec.Code, rec.Body.String())
		}
		var parsed map[string]any
		if err := json.NewDecoder(bytes.NewReader(rec.Body.Bytes())).Decode(&parsed); err != nil {
			t.Fatalf("%s: invalid JSON: %v", path, err)
		}
	}
	rec = doReq(t, srv, "127.0.0.1:1", "GET", "/api/v3/quota", "")
	var q map[string]any
	if err := json.NewDecoder(rec.Body).Decode(&q); err != nil {
		t.Fatal(err)
	}
	if q["total_used"].(float64) != 15 {
		t.Fatalf("total_used = %v, want 15 (real usage from the chat above)", q["total_used"])
	}
}

func TestChatNoAccounts503(t *testing.T) {
	srv, svc := testServer(t)
	if err := svc.Remove(context.Background(), "a1"); err != nil {
		t.Fatal(err)
	}
	rec := doReq(t, srv, "127.0.0.1:1", "POST", "/v1/chat/completions",
		`{"model":"m1","messages":[{"role":"user","content":"hi"}]}`)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503: %s", rec.Code, rec.Body.String())
	}
}

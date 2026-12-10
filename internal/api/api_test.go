package api

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/21xthSerenade/meguri/internal/accounts"
	"github.com/21xthSerenade/meguri/internal/app"
	"github.com/21xthSerenade/meguri/internal/auth"
	"github.com/21xthSerenade/meguri/internal/budget"
	"github.com/21xthSerenade/meguri/internal/chat"
	"github.com/21xthSerenade/meguri/internal/crypto"
	"github.com/21xthSerenade/meguri/internal/db"
	"github.com/21xthSerenade/meguri/internal/memory"
	"github.com/21xthSerenade/meguri/internal/observability"
	"github.com/21xthSerenade/meguri/internal/pricing"
	"github.com/21xthSerenade/meguri/internal/providers"
	"github.com/21xthSerenade/meguri/internal/quota"
	"github.com/21xthSerenade/meguri/internal/router"
)

type fakeBackend struct {
	// lastMessages captures the last Chat request's messages so
	// tests can prove what reached the model (attachment context,
	// image parts). Tests run sequentially; no mutex needed.
	lastMessages []providers.Message
	// toolRounds counts Chat calls that carried native tools, so
	// the agent native-tool test can script a tool_call round
	// followed by a final-text round.
	toolRounds int
}

func (f *fakeBackend) Chat(ctx context.Context, req providers.ChatRequest) (providers.ChatResponse, error) {
	f.lastMessages = req.Messages
	if len(req.Tools) > 0 {
		f.toolRounds++
		if f.toolRounds == 1 {
			// Round 1: the model makes a native tool call.
			return providers.ChatResponse{
				Model:   req.Model,
				Content: "writing the file",
				ToolCalls: []providers.ToolCall{{
					ID: "call_1", Name: "write_file",
					Arguments: `{"path":"index.html","content":"<h1>native e2e</h1>\n"}`,
				}},
				Usage:    providers.Usage{PromptTokens: 10, CompletionTokens: 5, TotalTokens: 15},
				Provider: "fake",
			}, nil
		}
		// Round 2 (tool result fed back): final text, no more calls.
		return providers.ChatResponse{
			Model:    req.Model,
			Content:  "Selesai.",
			Usage:    providers.Usage{PromptTokens: 12, CompletionTokens: 3, TotalTokens: 15},
			Provider: "fake",
		}, nil
	}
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

// fakeSearchBackend is a fakeBackend that also searches the web, so
// /v1/search tests can run without a real Perplexity account. The
// canned results and the injected error are set by the test.
type fakeSearchBackend struct {
	*fakeBackend
	lastSearch    providers.SearchRequest
	searchResults []providers.SearchResult
	searchErr     error
}

func (f *fakeSearchBackend) Search(ctx context.Context, req providers.SearchRequest) (providers.SearchResponse, error) {
	f.lastSearch = req
	if f.searchErr != nil {
		return providers.SearchResponse{}, f.searchErr
	}
	results := f.searchResults
	if results == nil {
		results = []providers.SearchResult{{Title: "Example", URL: "https://example.com", Snippet: "an example result"}}
	}
	return providers.SearchResponse{ID: "req-test", Results: results}, nil
}

func testServer(t *testing.T) (*Server, *accounts.Service) {
	t.Helper()
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })
	return testServerOnDB(t, database)
}

// testServerOnDB builds a server over an existing database (the
// caller owns the database: it may close and reopen it to prove
// persistence across a restart).
// testFakeBackends holds the backend instances the test registry
// built (one per provider id), so tests can inspect what reached
// the model. Rebuilt by every testServerOnDB call; tests run
// sequentially.
var testFakeBackends map[string]*fakeBackend

// testFakeSearchBackends holds the search backend instances the test
// registry built, like testFakeBackends for chat.
var testFakeSearchBackends map[string]*fakeSearchBackend

func testServerOnDB(t *testing.T, database *db.DB) (*Server, *accounts.Service) {
	t.Helper()
	testFakeBackends = map[string]*fakeBackend{}
	testFakeSearchBackends = map[string]*fakeSearchBackend{}
	reg := providers.NewRegistry()
	meta := providers.Metadata{ID: "fake", Name: "Fake", Tier: providers.TierFree, Auth: providers.AuthAPIKey, Capabilities: []providers.Capability{providers.CapChat}}
	models := []providers.ModelInfo{{ID: "m1", Capabilities: []providers.Capability{providers.CapChat}}}
	if err := reg.Register("fake", func(cfg providers.Config) (providers.Provider, error) {
		be := &fakeBackend{}
		testFakeBackends["fake"] = be
		return providers.NewBase(meta, models, be), nil
	}); err != nil {
		t.Fatal(err)
	}
	// Second fake provider (model m2, no account until a test adds
	// one): the compare fan-out test needs two distinct models.
	meta2 := providers.Metadata{ID: "fake2", Name: "Fake2", Tier: providers.TierFree, Auth: providers.AuthAPIKey, Capabilities: []providers.Capability{providers.CapChat}}
	models2 := []providers.ModelInfo{{ID: "m2", Capabilities: []providers.Capability{providers.CapChat}}}
	if err := reg.Register("fake2", func(cfg providers.Config) (providers.Provider, error) {
		be := &fakeBackend{}
		testFakeBackends["fake2"] = be
		return providers.NewBase(meta2, models2, be), nil
	}); err != nil {
		t.Fatal(err)
	}
	// Fake search provider (CapSearch + SearchBackend): /v1/search
	// tests add an account for it; other tests are unaffected.
	metaS := providers.Metadata{ID: "fakesearch", Name: "Fake Search", Tier: providers.TierFree, Auth: providers.AuthAPIKey, Capabilities: []providers.Capability{providers.CapChat, providers.CapSearch}}
	modelsS := []providers.ModelInfo{{ID: "ms", Capabilities: []providers.Capability{providers.CapChat, providers.CapSearch}}}
	if err := reg.Register("fakesearch", func(cfg providers.Config) (providers.Provider, error) {
		be := &fakeSearchBackend{fakeBackend: &fakeBackend{}}
		testFakeSearchBackends["fakesearch"] = be
		testFakeBackends["fakesearch"] = be.fakeBackend
		return providers.NewBase(metaS, modelsS, be), nil
	}); err != nil {
		t.Fatal(err)
	}
	key := make([]byte, crypto.DeviceKeySize)
	svc, err := accounts.New(database, reg, key)
	if err != nil {
		t.Fatal(err)
	}
	// A reopened file database already holds the accounts (restart
	// test): load them instead of re-adding.
	if err := svc.Load(context.Background()); err != nil {
		t.Fatal(err)
	}
	if svc.Get("a1") == nil {
		if _, err := svc.Add(context.Background(), db.ProviderAccount{ID: "a1", ProviderID: "fake", Name: "Test"}, "sk-test"); err != nil {
			t.Fatal(err)
		}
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
	eng.Registry = reg
	eng.Pricing = pricing.NewService(pricing.NewMemoryStore())
	sel.Spent = func() float64 { return ledger.Total() }
	srv, err := NewServer(eng, svc, &app.App{}, logger)
	if err != nil {
		t.Fatal(err)
	}
	srv.SetMemory(memory.NewService(database))
	// Chat persistence (Gap 5): attachments under a temp dir so the
	// test never writes into the repo.
	srv.SetChat(chat.NewService(database, t.TempDir()))
	// Local auth (Auth/Sync slice): wired with the same key + DB.
	// With no local account the dashboard gate stays open, so the
	// pre-auth tests below are unaffected.
	authSvc, err := auth.New(database, key)
	if err != nil {
		t.Fatal(err)
	}
	srv.SetAuth(authSvc)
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

func TestMemoryAPI(t *testing.T) {
	srv, _ := testServer(t)
	ctx := context.Background()

	// Settings defaults.
	rec := doReq(t, srv, "127.0.0.1:1", "GET", "/api/v3/memory/settings", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("settings status = %d: %s", rec.Code, rec.Body.String())
	}
	var st map[string]any
	if err := json.NewDecoder(rec.Body).Decode(&st); err != nil {
		t.Fatal(err)
	}
	if st["enabled"] != true || st["context_budget_tokens"].(float64) != 800 ||
		st["keeper_llm_enabled"] != false || st["keeper_model"] != "auto" {
		t.Fatalf("settings defaults = %v", st)
	}

	// Create two near-duplicate memories.
	var id1, id2 string
	for i, content := range []string{
		"Arief likes iced tea with lemon and honey",
		"Arief likes iced tea with honey and lemon",
	} {
		rec = doReq(t, srv, "127.0.0.1:1", "POST", "/api/v3/memory",
			`{"kind":"fact","content":"`+content+`","importance":0.8}`)
		if rec.Code != http.StatusCreated {
			t.Fatalf("create %d status = %d: %s", i, rec.Code, rec.Body.String())
		}
		var created map[string]any
		if err := json.NewDecoder(rec.Body).Decode(&created); err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			id1 = created["id"].(string)
		} else {
			id2 = created["id"].(string)
		}
	}
	// Invalid kind is rejected.
	rec = doReq(t, srv, "127.0.0.1:1", "POST", "/api/v3/memory",
		`{"kind":"nope","content":"x"}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("bad kind status = %d, want 400", rec.Code)
	}
	// Search finds both.
	rec = doReq(t, srv, "127.0.0.1:1", "GET", "/api/v3/memory?q=iced+tea", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("list status = %d", rec.Code)
	}
	var list map[string]any
	if err := json.NewDecoder(rec.Body).Decode(&list); err != nil {
		t.Fatal(err)
	}
	if list["count"].(float64) != 2 {
		t.Fatalf("search count = %v, want 2", list["count"])
	}
	// Chat injection: the last user message retrieves the facts as
	// one prepended system message; stored messages are untouched.
	msgs := []providers.Message{{Role: "user", Content: "what tea does Arief like?"}}
	aug := srv.memoryContextFor(ctx, msgs)
	if len(aug) != 2 || aug[0].Role != "system" ||
		!strings.Contains(aug[0].Content, "Meguri shared memory") ||
		!strings.Contains(aug[0].Content, "iced tea") {
		t.Fatalf("augmented messages = %+v", aug)
	}
	if len(msgs) != 1 {
		t.Fatal("memoryContextFor mutated the input slice")
	}
	// Keeper rules run proposes the merge (C3: it never applies
	// anything itself).
	rec = doReq(t, srv, "127.0.0.1:1", "POST", "/api/v3/memory/keeper/run",
		`{"mode":"rules"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("keeper run status = %d: %s", rec.Code, rec.Body.String())
	}
	var run map[string]any
	if err := json.NewDecoder(rec.Body).Decode(&run); err != nil {
		t.Fatal(err)
	}
	if run["merged"].(float64) != 0 || run["proposals"].(float64) != 1 {
		t.Fatalf("keeper merged = %v proposals = %v, want 0/1", run["merged"], run["proposals"])
	}
	if run["created_at"] == nil || run["created_at"] != run["started_at"] {
		t.Fatalf("keeper run created_at = %v, want the run start (C7)", run["created_at"])
	}
	// Both memories are still active until the proposal is approved.
	rec = doReq(t, srv, "127.0.0.1:1", "GET", "/api/v3/memory?status=active&limit=50", "")
	var active map[string]any
	if err := json.NewDecoder(rec.Body).Decode(&active); err != nil {
		t.Fatal(err)
	}
	if active["count"].(float64) != 2 {
		t.Fatalf("active count = %v, want 2 before approval", active["count"])
	}
	// The review queue holds only the proposal (C2).
	rec = doReq(t, srv, "127.0.0.1:1", "GET", "/api/v3/memory/events?proposals_only=true", "")
	var queue map[string]any
	if err := json.NewDecoder(rec.Body).Decode(&queue); err != nil {
		t.Fatal(err)
	}
	if queue["count"].(float64) != 1 {
		t.Fatalf("review queue count = %v, want 1: %v", queue["count"], queue["events"])
	}
	proposalID := queue["events"].([]any)[0].(map[string]any)["id"].(float64)
	// Approving the proposal applies the merge.
	rec = doReq(t, srv, "127.0.0.1:1", "POST",
		"/api/v3/memory/events/"+strconv.Itoa(int(proposalID))+"/review",
		`{"reviewed":true,"apply":true}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("approve status = %d: %s", rec.Code, rec.Body.String())
	}
	// Events show the merge log.
	rec = doReq(t, srv, "127.0.0.1:1", "GET", "/api/v3/memory/events?limit=50", "")
	var events map[string]any
	if err := json.NewDecoder(rec.Body).Decode(&events); err != nil {
		t.Fatal(err)
	}
	foundMerge := false
	for _, e := range events["events"].([]any) {
		if e.(map[string]any)["action"] == "merge" {
			foundMerge = true
		}
	}
	if !foundMerge {
		t.Fatalf("no merge event in %+v", events["events"])
	}
	// Export (md) includes the surviving memory.
	rec = doReq(t, srv, "127.0.0.1:1", "GET", "/api/v3/memory/export?format=md", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "iced tea") {
		t.Fatalf("export md status = %d: %q", rec.Code, rec.Body.String())
	}
	// LLM keeper without a ChatFunc fails honestly with 400.
	rec = doReq(t, srv, "127.0.0.1:1", "POST", "/api/v3/memory/keeper/run",
		`{"mode":"llm"}`)
	if rec.Code != http.StatusBadRequest ||
		!strings.Contains(rec.Body.String(), "llm keeper needs a connected account/model") {
		t.Fatalf("llm keeper status = %d, want 400 with honest error: %s", rec.Code, rec.Body.String())
	}
	// DELETE soft-archives; the row is still listed under archived.
	rec = doReq(t, srv, "127.0.0.1:1", "DELETE", "/api/v3/memory/"+id2, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("delete status = %d: %s", rec.Code, rec.Body.String())
	}
	var deleted map[string]any
	if err := json.NewDecoder(rec.Body).Decode(&deleted); err != nil {
		t.Fatal(err)
	}
	if deleted["status"] != "archived" {
		t.Fatalf("delete status = %v, want archived", deleted["status"])
	}
	rec = doReq(t, srv, "127.0.0.1:1", "GET", "/api/v3/memory?status=archived", "")
	var archived map[string]any
	if err := json.NewDecoder(rec.Body).Decode(&archived); err != nil {
		t.Fatal(err)
	}
	if archived["count"].(float64) < 1 {
		t.Fatalf("archived count = %v, want >= 1", archived["count"])
	}
	_ = id1
}

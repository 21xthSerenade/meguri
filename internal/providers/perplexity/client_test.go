package perplexity

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/21xthSerenade/meguri/internal/providers"
	"github.com/21xthSerenade/meguri/internal/providers/openaicompat"
)

// fakeUpstream serves both the Search API (/search) and the chat
// completions endpoint (/v1/chat/completions) in the documented
// shapes, and records what the client sent.
type fakeUpstream struct {
	t          *testing.T
	lastAuth   string
	lastSearch map[string]any
	searchCode int
	searchBody string
	chatCalls  int
}

func newFakeUpstream(t *testing.T) (*fakeUpstream, *httptest.Server) {
	t.Helper()
	f := &fakeUpstream{t: t, searchCode: http.StatusOK, searchBody: `{"id":"req-1","results":[
		{"title":"Meguri","url":"https://example.com/meguri","snippet":"Meguri is a local AI router.","date":"2026-12-09","last_updated":"2026-12-10"},
		{"title":"Perplexity Search API","url":"https://docs.perplexity.ai/docs/search/quickstart","snippet":"Send a query to POST /search and get ranked web results as JSON."}
	]}`}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		switch r.URL.Path {
		case "/search":
			f.lastAuth = r.Header.Get("Authorization")
			var decoded map[string]any
			if err := json.Unmarshal(body, &decoded); err != nil {
				t.Errorf("search body is not JSON: %v", err)
			}
			f.lastSearch = decoded
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(f.searchCode)
			_, _ = w.Write([]byte(f.searchBody))
		case "/v1/chat/completions":
			f.chatCalls++
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"chat-1","model":"sonar","choices":[{"message":{"role":"assistant","content":"hello from sonar"}}],"usage":{"prompt_tokens":3,"completion_tokens":2,"total_tokens":5}}`))
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	return f, srv
}

func TestSearch(t *testing.T) {
	f, srv := newFakeUpstream(t)
	chat := openaicompat.New(openaicompat.Config{
		Name:    "perplexity",
		BaseURL: srv.URL + "/v1",
		Keys:    []string{"pplx-test"},
		HTTP:    srv.Client(),
	})
	c := New(Config{Chat: chat, APIKey: "pplx-test", HTTP: srv.Client(), SearchURL: srv.URL + "/search"})

	out, err := c.Search(context.Background(), providers.SearchRequest{Query: "meguri", MaxResults: 3})
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if out.ID != "req-1" {
		t.Errorf("id = %q, want req-1", out.ID)
	}
	if len(out.Results) != 2 {
		t.Fatalf("results = %d, want 2", len(out.Results))
	}
	first := out.Results[0]
	if first.Title != "Meguri" || first.URL != "https://example.com/meguri" || first.Snippet != "Meguri is a local AI router." {
		t.Errorf("first result = %+v", first)
	}
	if first.Date != "2026-12-09" || first.LastUpdated != "2026-12-10" {
		t.Errorf("first dates = %q/%q", first.Date, first.LastUpdated)
	}
	// The second result has no dates: they stay empty, not "null".
	if out.Results[1].Date != "" || out.Results[1].LastUpdated != "" {
		t.Errorf("second dates = %q/%q, want empty", out.Results[1].Date, out.Results[1].LastUpdated)
	}
	// Auth + body the upstream saw.
	if f.lastAuth != "Bearer pplx-test" {
		t.Errorf("auth = %q, want Bearer pplx-test", f.lastAuth)
	}
	if f.lastSearch["query"] != "meguri" {
		t.Errorf("query = %v, want meguri", f.lastSearch["query"])
	}
	if f.lastSearch["max_results"] != float64(3) {
		t.Errorf("max_results = %v, want 3", f.lastSearch["max_results"])
	}
}

func TestSearchDefaultsAndClamps(t *testing.T) {
	f, srv := newFakeUpstream(t)
	chat := openaicompat.New(openaicompat.Config{
		Name: "perplexity", BaseURL: srv.URL + "/v1",
		Keys: []string{"pplx-test"}, HTTP: srv.Client(),
	})
	c := New(Config{Chat: chat, APIKey: "pplx-test", HTTP: srv.Client(), SearchURL: srv.URL + "/search"})

	// 0 means the default 10.
	if _, err := c.Search(context.Background(), providers.SearchRequest{Query: "x"}); err != nil {
		t.Fatalf("Search default: %v", err)
	}
	if f.lastSearch["max_results"] != float64(10) {
		t.Errorf("default max_results = %v, want 10", f.lastSearch["max_results"])
	}
	// Over the web cap clamps to 20 instead of erroring.
	if _, err := c.Search(context.Background(), providers.SearchRequest{Query: "x", MaxResults: 99}); err != nil {
		t.Fatalf("Search clamp: %v", err)
	}
	if f.lastSearch["max_results"] != float64(20) {
		t.Errorf("clamped max_results = %v, want 20", f.lastSearch["max_results"])
	}
	// People search allows up to 50.
	if _, err := c.Search(context.Background(), providers.SearchRequest{Query: "x", MaxResults: 99, SearchType: "people"}); err != nil {
		t.Fatalf("Search people clamp: %v", err)
	}
	if f.lastSearch["max_results"] != float64(50) {
		t.Errorf("people max_results = %v, want 50", f.lastSearch["max_results"])
	}
	if f.lastSearch["search_type"] != "people" {
		t.Errorf("search_type = %v, want people", f.lastSearch["search_type"])
	}
}

func TestSearchUpstreamError(t *testing.T) {
	f, srv := newFakeUpstream(t)
	f.searchCode = http.StatusUnauthorized
	f.searchBody = `{"detail":"Invalid API key"}`
	chat := openaicompat.New(openaicompat.Config{
		Name: "perplexity", BaseURL: srv.URL + "/v1",
		Keys: []string{"pplx-bad"}, HTTP: srv.Client(),
	})
	c := New(Config{Chat: chat, APIKey: "pplx-bad", HTTP: srv.Client(), SearchURL: srv.URL + "/search"})

	_, err := c.Search(context.Background(), providers.SearchRequest{Query: "x"})
	if err == nil {
		t.Fatal("Search with 401 upstream should fail")
	}
	var se *providers.StatusError
	if !errors.As(err, &se) || se.StatusCode != http.StatusUnauthorized {
		t.Errorf("err = %v, want StatusError 401", err)
	}
}

func TestSearchWithoutKey(t *testing.T) {
	_, srv := newFakeUpstream(t)
	chat := openaicompat.New(openaicompat.Config{
		Name: "perplexity", BaseURL: srv.URL + "/v1",
		HTTP: srv.Client(),
	})
	c := New(Config{Chat: chat, HTTP: srv.Client(), SearchURL: srv.URL + "/search"})

	_, err := c.Search(context.Background(), providers.SearchRequest{Query: "x"})
	if err == nil {
		t.Fatal("Search without a key should fail")
	}
	var se *providers.StatusError
	if !errors.As(err, &se) || se.StatusCode != http.StatusUnauthorized {
		t.Errorf("err = %v, want StatusError 401", err)
	}
}

func TestChatDelegation(t *testing.T) {
	// Wrapping Perplexity must not change chat: the sonar call still
	// reaches the chat endpoint and comes back.
	f, srv := newFakeUpstream(t)
	chat := openaicompat.New(openaicompat.Config{
		Name: "perplexity", BaseURL: srv.URL + "/v1",
		Keys: []string{"pplx-test"}, HTTP: srv.Client(),
	})
	c := New(Config{Chat: chat, APIKey: "pplx-test", HTTP: srv.Client(), SearchURL: srv.URL + "/search"})

	resp, err := c.Chat(context.Background(), providers.ChatRequest{
		Model:    "sonar",
		Messages: []providers.Message{{Role: "user", Content: "hi"}},
	})
	if err != nil {
		t.Fatalf("Chat: %v", err)
	}
	if !strings.Contains(resp.Content, "hello from sonar") {
		t.Errorf("content = %q", resp.Content)
	}
	if f.chatCalls != 1 {
		t.Errorf("chatCalls = %d, want 1", f.chatCalls)
	}
	if !c.HasCredential() {
		t.Error("HasCredential should be true with a key")
	}
	if c.SearchURL() != srv.URL+"/search" {
		t.Errorf("SearchURL = %q", c.SearchURL())
	}
}

package openaicompat_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/21xthSerenade/meguri/internal/providers"
	"github.com/21xthSerenade/meguri/internal/providers/openaicompat"
)

func newTestClient(srv *httptest.Server) *openaicompat.Client {
	c := openaicompat.New(openaicompat.Config{
		Name:    "test",
		BaseURL: srv.URL,
		Keys:    []string{"key-1"},
		Models:  []providers.ModelInfo{{ID: "m1", ContextTokens: 1000}},
	})
	c.SetHTTP(srv.Client())
	return c
}

func TestChatRoundTrip(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/chat/completions" {
			t.Errorf("path = %s, want /chat/completions", r.URL.Path)
		}
		if got := r.Header.Get("Authorization"); got != "Bearer key-1" {
			t.Errorf("Authorization = %q, want Bearer key-1", got)
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"model":"m1","choices":[{"message":{"content":"hello"}}],"usage":{"prompt_tokens":3,"completion_tokens":4,"total_tokens":7,"prompt_tokens_details":{"cached_tokens":1}}}`))
	}))
	defer srv.Close()
	c := newTestClient(srv)
	resp, err := c.Chat(context.Background(), providers.ChatRequest{
		Model: "m1", Messages: []providers.Message{{Role: "user", Content: "hi"}},
	})
	if err != nil {
		t.Fatalf("Chat: %v", err)
	}
	if resp.Content != "hello" || resp.Usage.TotalTokens != 7 || resp.Usage.CachedPromptTokens != 1 {
		t.Fatalf("resp = %+v, want hello/7/1 cached", resp)
	}
}

func TestChatStreamRoundTrip(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.Write([]byte("data: {\"model\":\"m1\",\"choices\":[{\"delta\":{\"content\":\"hel\"}}]}\n\ndata: {\"model\":\"m1\",\"choices\":[{\"delta\":{\"content\":\"lo\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n"))
	}))
	defer srv.Close()
	c := newTestClient(srv)
	var got string
	var done bool
	err := c.ChatStream(context.Background(), providers.ChatRequest{Model: "m1"}, func(ch providers.StreamChunk) error {
		got += ch.Content
		if ch.Done {
			done = true
		}
		return nil
	})
	if err != nil {
		t.Fatalf("ChatStream: %v", err)
	}
	if got != "hello" || !done {
		t.Fatalf("stream = %q done=%v, want hello/true", got, done)
	}
}

func TestChat401IsRetryable(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		w.Write([]byte(`{"error":"bad key"}`))
	}))
	defer srv.Close()
	c := newTestClient(srv)
	_, err := c.Chat(context.Background(), providers.ChatRequest{Model: "m1"})
	if err == nil {
		t.Fatal("Chat with 401 succeeded, want error")
	}
	if !providers.IsRetryable(err) {
		t.Fatalf("401 error not retryable: %v", err)
	}
	if providers.StatusCodeOf(err) != 401 {
		t.Fatalf("status = %d, want 401", providers.StatusCodeOf(err))
	}
}

func TestDiscoverModelsFiltersNonChat(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"data":[{"id":"m1"},{"id":"whisper-1"},{"id":"text-embedding-3-small"},{"id":"brand-new-chat-model"}]}`))
	}))
	defer srv.Close()
	c := newTestClient(srv)
	models, err := c.DiscoverModels(context.Background())
	if err != nil {
		t.Fatalf("DiscoverModels: %v", err)
	}
	ids := []string{}
	for _, m := range models {
		ids = append(ids, m.ID)
	}
	if len(ids) != 2 || ids[0] != "m1" || ids[1] != "brand-new-chat-model" {
		t.Fatalf("models = %v, want [m1 brand-new-chat-model]", ids)
	}
	// Known model keeps its enriched info.
	if models[0].ContextTokens != 1000 {
		t.Fatalf("known model context = %d, want 1000 (enriched from static list)", models[0].ContextTokens)
	}
}

func TestHasCredential(t *testing.T) {
	c := openaicompat.New(openaicompat.Config{Name: "t", BaseURL: "http://x", Keys: []string{""}})
	if c.HasCredential() {
		t.Error("empty key reported as credential")
	}
	c2 := openaicompat.New(openaicompat.Config{Name: "t", BaseURL: "http://x", Keys: []string{"k"}})
	if !c2.HasCredential() {
		t.Error("real key not reported as credential")
	}
}

func TestChatRequiresKey(t *testing.T) {
	c := openaicompat.New(openaicompat.Config{Name: "t", BaseURL: "http://127.0.0.1:1"})
	_, err := c.Chat(context.Background(), providers.ChatRequest{Model: "m1"})
	if err == nil || !strings.Contains(err.Error(), "no API key") {
		t.Fatalf("err = %v, want no-API-key error", err)
	}
}

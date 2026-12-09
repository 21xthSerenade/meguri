package anthropic

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/21xthSerenade/meguri/internal/providers"
)

func TestMetadata(t *testing.T) {
	if Metadata.ID != "anthropic" || Metadata.Name != "Anthropic" {
		t.Fatalf("metadata = %s/%s", Metadata.ID, Metadata.Name)
	}
	if Metadata.PricingURL == "" {
		t.Fatal("Anthropic has no official pricing URL declared")
	}
	if len(StaticModels) == 0 {
		t.Fatal("static fallback model list is empty")
	}
}

func TestNewWithoutKeyReportsNoKeyYet(t *testing.T) {
	p := New(providers.Config{})
	if p.Health() != providers.HealthNoKeyYet {
		t.Fatalf("health = %s, want No key yet", p.Health())
	}
}

func TestChatTranslatesMessagesAPI(t *testing.T) {
	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/messages" {
			t.Errorf("path = %s, want /v1/messages", r.URL.Path)
		}
		if got := r.Header.Get("x-api-key"); got != "k" {
			t.Errorf("x-api-key = %q, want k", got)
		}
		if got := r.Header.Get("anthropic-version"); got != "2023-06-01" {
			t.Errorf("anthropic-version = %q", got)
		}
		raw, _ := io.ReadAll(r.Body)
		if err := json.Unmarshal(raw, &gotBody); err != nil {
			t.Fatal(err)
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"model":"claude-sonnet-4-5","content":[{"type":"text","text":"hello"}],"usage":{"input_tokens":8,"output_tokens":3}}`))
	}))
	defer srv.Close()
	client := newClient(srv.URL, []string{"k"}, providers.Config{})
	client.SetHTTP(srv.Client())
	p := &Provider{providers.NewBase(Metadata, StaticModels, client)}
	resp, err := p.Chat(context.Background(), providers.ChatRequest{
		Messages: []providers.Message{
			{Role: "system", Content: "be helpful"},
			{Role: "user", Content: "hi"},
		},
	})
	if err != nil {
		t.Fatalf("Chat: %v", err)
	}
	if resp.Content != "hello" || resp.Usage.TotalTokens != 11 {
		t.Fatalf("resp = %+v, want hello/11", resp)
	}
	// System prompt must be a top-level field, not a message.
	if gotBody["system"] != "be helpful" {
		t.Fatalf("system = %v, want 'be helpful'", gotBody["system"])
	}
	msgs, _ := gotBody["messages"].([]any)
	if len(msgs) != 1 {
		t.Fatalf("messages = %v, want exactly the user turn", gotBody["messages"])
	}
}

func TestChatStreamParsesEvents(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.Write([]byte("data: {\"type\":\"content_block_delta\",\"delta\":{\"type\":\"text_delta\",\"text\":\"hel\"}}\n\ndata: {\"type\":\"content_block_delta\",\"delta\":{\"type\":\"text_delta\",\"text\":\"lo\"}}\n\ndata: {\"type\":\"message_stop\"}\n\n"))
	}))
	defer srv.Close()
	client := newClient(srv.URL, []string{"k"}, providers.Config{})
	client.SetHTTP(srv.Client())
	p := &Provider{providers.NewBase(Metadata, StaticModels, client)}
	var got string
	var done bool
	err := p.ChatStream(context.Background(), providers.ChatRequest{Model: "claude-sonnet-4-5"}, func(ch providers.StreamChunk) error {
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

func TestDiscoverModels(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"data":[{"id":"claude-sonnet-4-5"},{"id":"claude-opus-4-5"}]}`))
	}))
	defer srv.Close()
	client := newClient(srv.URL, []string{"k"}, providers.Config{})
	client.SetHTTP(srv.Client())
	models, err := client.DiscoverModels(context.Background())
	if err != nil {
		t.Fatalf("DiscoverModels: %v", err)
	}
	if len(models) != 2 {
		t.Fatalf("models = %v, want 2", models)
	}
	// Known model keeps its static context size.
	if models[0].ContextTokens != 200000 {
		t.Fatalf("context = %d, want 200000", models[0].ContextTokens)
	}
}

func TestPricingAndQuotaSources(t *testing.T) {
	if PricingSource().URL() != PricingURL || PricingURL == "" {
		t.Fatal("Anthropic pricing source not declared")
	}
	if HasQuotaEndpoint() {
		t.Fatal("Anthropic reports a quota endpoint it does not have")
	}
}

func TestBearerClientPrependsSystemPrefix(t *testing.T) {
	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &gotBody)
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"model":"m","content":[{"type":"text","text":"x"}],"usage":{"input_tokens":1,"output_tokens":1}}`))
	}))
	defer srv.Close()
	client := NewBearerClient("t", srv.URL, func(ctx context.Context) (string, error) { return "tok", nil },
		map[string]string{"x-app": "cli"}, StaticModels, "PREFIX:")
	client.SetHTTP(srv.Client())
	_, err := client.Chat(context.Background(), providers.ChatRequest{
		Model: "m", Messages: []providers.Message{{Role: "user", Content: "hi"}},
	})
	if err != nil {
		t.Fatalf("Chat: %v", err)
	}
	sys, _ := gotBody["system"].(string)
	if !strings.HasPrefix(sys, "PREFIX:") {
		t.Fatalf("system = %q, want PREFIX: prefix", sys)
	}
	if _, err := client.DiscoverModels(context.Background()); err == nil {
		t.Fatal("bearer client DiscoverModels succeeded, want static-list error")
	}
}

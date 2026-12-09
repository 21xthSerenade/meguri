package custom

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/21xthSerenade/meguri/internal/providers"
	"github.com/21xthSerenade/meguri/internal/providers/openaicompat"
)

func TestMetadata(t *testing.T) {
	if Metadata.ID != "custom" {
		t.Fatalf("id = %s, want custom", Metadata.ID)
	}
	if len(StaticModels) != 0 {
		t.Fatal("custom static list must be empty: models are auto-detected")
	}
}

func TestNewRequiresEndpointForHealth(t *testing.T) {
	p := New(providers.Config{APIKey: "k"})
	// No endpoint configured: any call fails, health is Not connected.
	if p.Health() != providers.HealthNotConnected {
		t.Fatalf("health = %s, want Not connected", p.Health())
	}
}

func TestDetectModelsFromEndpoint(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"data":[{"id":"llama3.1:8b"},{"id":"qwen2.5:7b"}]}`))
	}))
	defer srv.Close()
	client := openaicompat.New(openaicompat.Config{
		Name: "custom", BaseURL: srv.URL, Keys: []string{""}, Models: nil,
	})
	client.SetHTTP(srv.Client())
	p := &Provider{providers.NewBase(Metadata, nil, client)}
	models, err := DetectModels(context.Background(), p)
	if err != nil {
		t.Fatalf("DetectModels: %v", err)
	}
	if len(models) != 2 || models[0].ID != "llama3.1:8b" {
		t.Fatalf("models = %v, want llama3.1:8b + qwen2.5:7b", models)
	}
}

func TestChatAgainstCustomEndpoint(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"model":"llama3.1:8b","choices":[{"message":{"content":"local ok"}}],"usage":{"prompt_tokens":2,"completion_tokens":2,"total_tokens":4}}`))
	}))
	defer srv.Close()
	client := newClient(srv.URL, nil, providers.Config{})
	client.SetHTTP(srv.Client())
	p := &Provider{providers.NewBase(Metadata, nil, client)}
	resp, err := p.Chat(context.Background(), providers.ChatRequest{
		Model: "llama3.1:8b", Messages: []providers.Message{{Role: "user", Content: "hi"}},
	})
	if err != nil {
		t.Fatalf("Chat: %v", err)
	}
	if resp.Content != "local ok" {
		t.Fatalf("resp = %q, want 'local ok'", resp.Content)
	}
}

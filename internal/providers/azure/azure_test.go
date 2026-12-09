package azure_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/21xthSerenade/meguri/internal/providers"
	"github.com/21xthSerenade/meguri/internal/providers/azure"
)

func fakeAzure(t *testing.T) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// api-key header, never Bearer, for key auth.
		if r.Header.Get("api-key") != "az-key" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if r.URL.Query().Get("api-version") != azure.DefaultAPIVersion {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte("missing api-version"))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/openai/deployments" && r.Method == http.MethodGet:
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": []map[string]any{{"id": "gpt-4o", "model": "gpt-4o"}},
			})
		case strings.HasSuffix(r.URL.Path, "/chat/completions") && r.Method == http.MethodPost:
			_ = json.NewEncoder(w).Encode(map[string]any{
				"choices": []map[string]any{{"message": map[string]any{"content": "azure ok"}}},
				"model":   "gpt-4o",
				"usage":   map[string]any{"prompt_tokens": 4, "completion_tokens": 2, "total_tokens": 6},
			})
		default:
			http.NotFound(w, r)
		}
	}))
}

func TestAzureChatAndDiscover(t *testing.T) {
	srv := fakeAzure(t)
	defer srv.Close()
	ctx := context.Background()
	c := azure.New(azure.Config{
		BaseURL: srv.URL + "/openai/deployments/gpt-4o",
		APIKey:  "az-key",
	})
	models, err := c.DiscoverModels(ctx)
	if err != nil {
		t.Fatalf("DiscoverModels: %v", err)
	}
	if len(models) != 1 || models[0].ID != "gpt-4o" {
		t.Fatalf("DiscoverModels = %v, want [gpt-4o]", models)
	}
	if err := c.Test(ctx); err != nil {
		t.Fatalf("Test: %v", err)
	}
	resp, err := c.Chat(ctx, providers.ChatRequest{Model: "gpt-4o", Messages: []providers.Message{{Role: "user", Content: "hi"}}})
	if err != nil {
		t.Fatalf("Chat: %v", err)
	}
	if resp.Content != "azure ok" || resp.Usage.TotalTokens != 6 {
		t.Fatalf("Chat = %+v, want content azure ok, 6 tokens", resp)
	}
}

func TestAzureNeedsDeploymentURL(t *testing.T) {
	ctx := context.Background()
	c := azure.New(azure.Config{APIKey: "az-key"})
	if _, err := c.Chat(ctx, providers.ChatRequest{Model: "gpt-4o"}); err == nil {
		t.Fatal("Chat without a deployment URL succeeded, want refusal")
	}
	if !c.HasCredential() {
		t.Fatal("HasCredential = false with a key")
	}
	if azure.New(azure.Config{}).HasCredential() {
		t.Fatal("HasCredential = true with no credential")
	}
}

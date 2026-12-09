package bedrock_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/21xthSerenade/meguri/internal/providers"
	"github.com/21xthSerenade/meguri/internal/providers/bedrock"
)

// TestBedrockConverseAgainstFake drives Chat + DiscoverModels against
// a fake Bedrock that checks the SigV4 Authorization header shape and
// answers the Converse + foundation-models shapes.
func TestBedrockConverseAgainstFake(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth := r.Header.Get("Authorization")
		if !strings.HasPrefix(auth, "AWS4-HMAC-SHA256 Credential=AKID/") {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if r.Header.Get("X-Amz-Date") == "" || r.Header.Get("X-Amz-Content-Sha256") == "" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/foundation-models" && r.Method == http.MethodGet:
			_ = json.NewEncoder(w).Encode(map[string]any{
				"modelSummaries": []map[string]any{
					{"modelId": "anthropic.claude-sonnet-4-5-20250929-v1:0", "modelName": "Claude Sonnet 4.5"},
					{"modelId": "amazon.titan-embed-text-v1", "modelName": "Titan Embeddings"},
				},
			})
		case strings.HasPrefix(r.URL.Path, "/model/") && strings.HasSuffix(r.URL.Path, "/converse"):
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			msgs, _ := body["messages"].([]any)
			if len(msgs) == 0 {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"output": map[string]any{"message": map[string]any{"content": []map[string]any{{"text": "bedrock ok"}}}},
				"usage":  map[string]any{"inputTokens": 5, "outputTokens": 3, "totalTokens": 8},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	ctx := context.Background()
	c := bedrock.New(bedrock.Config{
		BaseURL:   srv.URL,
		AccessKey: "AKID",
		Secret:    "secret",
		Region:    "us-east-1",
		// Short timeout: a wiring bug must fail in seconds, not after
		// the 120s default upstream timeout times retries.
		HTTP: &http.Client{Timeout: 5 * time.Second},
	})
	models, err := c.DiscoverModels(ctx)
	if err != nil {
		t.Fatalf("DiscoverModels: %v", err)
	}
	// The embedding model is filtered out; the chat model stays.
	if len(models) != 1 || models[0].ID != "anthropic.claude-sonnet-4-5-20250929-v1:0" {
		t.Fatalf("DiscoverModels = %v, want [anthropic.claude-sonnet-4-5-20250929-v1:0]", models)
	}
	if err := c.Test(ctx); err != nil {
		t.Fatalf("Test: %v", err)
	}
	resp, err := c.Chat(ctx, providers.ChatRequest{
		Model:    "anthropic.claude-sonnet-4-5-20250929-v1:0",
		Messages: []providers.Message{{Role: "user", Content: "hi"}},
	})
	if err != nil {
		t.Fatalf("Chat: %v", err)
	}
	if resp.Content != "bedrock ok" || resp.Usage.TotalTokens != 8 {
		t.Fatalf("Chat = %+v, want content bedrock ok, 8 tokens", resp)
	}
	// ChatStream emits the whole answer as one chunk (documented).
	var got string
	var done bool
	err = c.ChatStream(ctx, providers.ChatRequest{
		Model:    "anthropic.claude-sonnet-4-5-20250929-v1:0",
		Messages: []providers.Message{{Role: "user", Content: "hi"}},
	}, func(ch providers.StreamChunk) error {
		got += ch.Content
		done = done || ch.Done
		return nil
	})
	if err != nil || got != "bedrock ok" || !done {
		t.Fatalf("ChatStream: got=%q done=%v err=%v", got, done, err)
	}
	if bedrock.New(bedrock.Config{AccessKey: "AKID"}).HasCredential() {
		t.Fatal("HasCredential = true with a key but no secret")
	}
}

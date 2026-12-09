package vertex_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/21xthSerenade/meguri/internal/providers"
	"github.com/21xthSerenade/meguri/internal/providers/vertex"
)

func fakeVertex(t *testing.T) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer tok-123" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/publishers/google/models" && r.Method == http.MethodGet:
			_ = json.NewEncoder(w).Encode(map[string]any{
				"models": []map[string]any{
					{"name": "projects/p/locations/us-central1/publishers/google/models/gemini-2.5-flash", "displayName": "Gemini 2.5 Flash"},
				},
			})
		case strings.HasSuffix(r.URL.Path, ":generateContent") && r.Method == http.MethodPost:
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			contents, _ := body["contents"].([]any)
			if len(contents) == 0 {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			// System must arrive as systemInstruction, not as a content.
			if _, ok := body["systemInstruction"]; !ok {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte("missing systemInstruction"))
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"candidates": []map[string]any{{"content": map[string]any{"parts": []map[string]any{{"text": "vertex ok"}}}}},
				"usageMetadata": map[string]any{
					"promptTokenCount": 6, "candidatesTokenCount": 4, "totalTokenCount": 10,
				},
			})
		default:
			http.NotFound(w, r)
		}
	}))
}

func TestVertexChatAndDiscover(t *testing.T) {
	srv := fakeVertex(t)
	defer srv.Close()
	ctx := context.Background()
	c := vertex.New(vertex.Config{
		BaseURL: srv.URL,
		TokenFn: func(ctx context.Context) (string, error) { return "tok-123", nil },
	})
	models, err := c.DiscoverModels(ctx)
	if err != nil {
		t.Fatalf("DiscoverModels: %v", err)
	}
	if len(models) != 1 || models[0].ID != "gemini-2.5-flash" {
		t.Fatalf("DiscoverModels = %v, want [gemini-2.5-flash]", models)
	}
	if err := c.Test(ctx); err != nil {
		t.Fatalf("Test: %v", err)
	}
	resp, err := c.Chat(ctx, providers.ChatRequest{
		Model: "gemini-2.5-flash",
		Messages: []providers.Message{
			{Role: "system", Content: "be brief"},
			{Role: "user", Content: "hi"},
		},
	})
	if err != nil {
		t.Fatalf("Chat: %v", err)
	}
	if resp.Content != "vertex ok" || resp.Usage.TotalTokens != 10 {
		t.Fatalf("Chat = %+v, want content vertex ok, 10 tokens", resp)
	}
}

func TestVertexNeedsEndpoint(t *testing.T) {
	ctx := context.Background()
	c := vertex.New(vertex.Config{APIKey: "k"})
	if _, err := c.Chat(ctx, providers.ChatRequest{Model: "gemini-2.5-flash"}); err == nil {
		t.Fatal("Chat without an endpoint succeeded, want refusal")
	}
}

package replicate_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/21xthSerenade/meguri/internal/providers"
	"github.com/21xthSerenade/meguri/internal/providers/replicate"
)

func fakeReplicate(t *testing.T) *httptest.Server {
	t.Helper()
	var polls atomic.Int32
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer r8-test" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/models/meta/meta-llama-3-70b-instruct":
			_ = json.NewEncoder(w).Encode(map[string]any{"owner": "meta", "name": "meta-llama-3-70b-instruct"})
		case r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/models/") && strings.HasSuffix(r.URL.Path, "/predictions"):
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			input, _ := body["input"].(map[string]any)
			if input["prompt"] == nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id": "pred-1", "status": "processing",
				"urls": map[string]any{"get": "/predictions/pred-1"},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/predictions/pred-1":
			n := polls.Add(1)
			if n < 2 {
				_ = json.NewEncoder(w).Encode(map[string]any{"id": "pred-1", "status": "processing"})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id": "pred-1", "status": "succeeded",
				"output": []string{"replicate ", "ok"},
			})
		default:
			http.NotFound(w, r)
		}
	}))
}

func TestReplicateChatPollsToSuccess(t *testing.T) {
	srv := fakeReplicate(t)
	defer srv.Close()
	ctx := context.Background()
	c := replicate.New(replicate.Config{
		BaseURL: srv.URL,
		APIKey:  "r8-test",
		Models: []providers.ModelInfo{
			{ID: "meta/meta-llama-3-70b-instruct", Capabilities: []providers.Capability{providers.CapChat}},
		},
		PollInterval: 5 * time.Millisecond,
		PollTimeout:  10 * time.Second,
	})
	if err := c.Test(ctx); err != nil {
		t.Fatalf("Test: %v", err)
	}
	models, err := c.DiscoverModels(ctx)
	if err != nil || len(models) != 1 {
		t.Fatalf("DiscoverModels = %v, %v", models, err)
	}
	resp, err := c.Chat(ctx, providers.ChatRequest{
		Model:    "meta/meta-llama-3-70b-instruct",
		Messages: []providers.Message{{Role: "system", Content: "be brief"}, {Role: "user", Content: "hi"}},
	})
	if err != nil {
		t.Fatalf("Chat: %v", err)
	}
	if resp.Content != "replicate ok" {
		t.Fatalf("Chat = %q, want %q", resp.Content, "replicate ok")
	}
	// A bare model id (no owner/name) refuses honestly.
	if _, err := c.Chat(ctx, providers.ChatRequest{Model: "bare-name"}); err == nil {
		t.Fatal("Chat with a bare model id succeeded, want refusal")
	}
}

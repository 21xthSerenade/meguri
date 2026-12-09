package stability_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/21xthSerenade/meguri/internal/providers"
	"github.com/21xthSerenade/meguri/internal/providers/stability"
)

func fakeStability(t *testing.T) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer sk-stab" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/v1/engines/list" && r.Method == http.MethodGet:
			_ = json.NewEncoder(w).Encode(map[string]any{
				"engines": []map[string]any{
					{"id": "stable-diffusion-xl-1024-v1-0", "name": "Stable Diffusion XL", "type": "PICTURE"},
					{"id": "stable-audio-2", "name": "Stable Audio", "type": "AUDIO"},
				},
			})
		case strings.HasSuffix(r.URL.Path, "/text-to-image") && r.Method == http.MethodPost:
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			prompts, _ := body["text_prompts"].([]any)
			if len(prompts) == 0 {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"artifacts": []map[string]any{{
					"base64":       base64.StdEncoding.EncodeToString([]byte("fake-png")),
					"finishReason": "SUCCESS",
				}},
			})
		default:
			http.NotFound(w, r)
		}
	}))
}

func TestStabilityImageAndEngines(t *testing.T) {
	srv := fakeStability(t)
	defer srv.Close()
	ctx := context.Background()
	c := stability.New(stability.Config{BaseURL: srv.URL, APIKey: "sk-stab"})
	models, err := c.DiscoverModels(ctx)
	if err != nil {
		t.Fatalf("DiscoverModels: %v", err)
	}
	// Only the PICTURE engine is listed; the AUDIO engine is not.
	if len(models) != 1 || models[0].ID != "stable-diffusion-xl-1024-v1-0" {
		t.Fatalf("DiscoverModels = %v, want [stable-diffusion-xl-1024-v1-0]", models)
	}
	if err := c.Test(ctx); err != nil {
		t.Fatalf("Test: %v", err)
	}
	out, err := c.GenerateImage(ctx, providers.ImageRequest{Prompt: "a sakura tree", Size: "1024x1024"})
	if err != nil {
		t.Fatalf("GenerateImage: %v", err)
	}
	if len(out.Images) != 1 || out.Images[0].B64 == "" {
		t.Fatalf("GenerateImage = %+v, want one image", out)
	}
	raw, err := base64.StdEncoding.DecodeString(out.Images[0].B64)
	if err != nil || string(raw) != "fake-png" {
		t.Fatalf("image bytes = %q, %v", raw, err)
	}
	// Chat refuses with the media-only message.
	if _, err := c.Chat(ctx, providers.ChatRequest{Model: "x"}); err == nil || !strings.Contains(err.Error(), "image generation only") {
		t.Fatalf("Chat err = %v, want media-only refusal", err)
	}
}

package elevenlabs_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/21xthSerenade/meguri/internal/providers"
	"github.com/21xthSerenade/meguri/internal/providers/elevenlabs"
)

func fakeElevenLabs(t *testing.T) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("xi-api-key") != "sk-el" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch {
		case r.URL.Path == "/v1/models" && r.Method == http.MethodGet:
			// A bare array, not {"data": [...]}.
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{"model_id": "eleven_multilingual_v2", "name": "Eleven Multilingual v2"},
				{"model_id": "eleven_turbo_v2_5", "name": "Eleven Turbo v2.5"},
			})
		case strings.HasPrefix(r.URL.Path, "/v1/text-to-speech/") && r.Method == http.MethodPost:
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body["text"] == nil || body["model_id"] == nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			w.Header().Set("Content-Type", "audio/mpeg")
			_, _ = w.Write([]byte("fake-mp3"))
		default:
			http.NotFound(w, r)
		}
	}))
}

func TestElevenLabsSpeechAndModels(t *testing.T) {
	srv := fakeElevenLabs(t)
	defer srv.Close()
	ctx := context.Background()
	c := elevenlabs.New(elevenlabs.Config{BaseURL: srv.URL, APIKey: "sk-el"})
	models, err := c.DiscoverModels(ctx)
	if err != nil {
		t.Fatalf("DiscoverModels: %v", err)
	}
	if len(models) != 2 || models[0].ID != "eleven_multilingual_v2" {
		t.Fatalf("DiscoverModels = %v, want [eleven_multilingual_v2 eleven_turbo_v2_5]", models)
	}
	if err := c.Test(ctx); err != nil {
		t.Fatalf("Test: %v", err)
	}
	out, err := c.TextToSpeech(ctx, providers.SpeechRequest{Input: "halo dunia"})
	if err != nil {
		t.Fatalf("TextToSpeech: %v", err)
	}
	if string(out.Audio) != "fake-mp3" || out.ContentType != "audio/mpeg" {
		t.Fatalf("TextToSpeech = %+v, want fake-mp3 audio/mpeg", out)
	}
	if _, err := c.Chat(ctx, providers.ChatRequest{Model: "x"}); err == nil || !strings.Contains(err.Error(), "text-to-speech only") {
		t.Fatalf("Chat err = %v, want media-only refusal", err)
	}
}

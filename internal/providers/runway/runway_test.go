package runway_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/21xthSerenade/meguri/internal/providers"
	"github.com/21xthSerenade/meguri/internal/providers/runway"
)

func fakeRunway(t *testing.T) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer rw-test" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if r.Header.Get("X-Runway-Version") != runway.APIVersion {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte("missing X-Runway-Version"))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/text_to_video":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body["promptText"] == nil || body["model"] == nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "task-1", "status": "PENDING"})
		case r.Method == http.MethodPost && r.URL.Path == "/v1/image_to_video":
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "task-2", "status": "RUNNING"})
		case r.Method == http.MethodGet && r.URL.Path == "/v1/tasks/task-1":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id": "task-1", "status": "SUCCEEDED",
				"output": []string{"https://cdn.runway.example/v/task-1.mp4"},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/v1/tasks/meguri-test-probe":
			http.NotFound(w, r)
		default:
			http.NotFound(w, r)
		}
	}))
}

func TestRunwayVideoAndStatus(t *testing.T) {
	srv := fakeRunway(t)
	defer srv.Close()
	ctx := context.Background()
	c := runway.New(runway.Config{BaseURL: srv.URL, APIKey: "rw-test"})
	// Test passes: the probe task 404s, which proves the key is accepted.
	if err := c.Test(ctx); err != nil {
		t.Fatalf("Test: %v", err)
	}
	models, err := c.DiscoverModels(ctx)
	if err != nil || len(models) != 2 {
		t.Fatalf("DiscoverModels = %v, %v", models, err)
	}
	task, err := c.GenerateVideo(ctx, providers.VideoRequest{Prompt: "a sakura petal falling"})
	if err != nil {
		t.Fatalf("GenerateVideo: %v", err)
	}
	if task.TaskID != "task-1" || task.Status != "queued" {
		t.Fatalf("GenerateVideo = %+v, want task-1 queued", task)
	}
	imgTask, err := c.GenerateVideo(ctx, providers.VideoRequest{Prompt: "animate this", ImageB64: "aGVsbG8="})
	if err != nil || imgTask.TaskID != "task-2" {
		t.Fatalf("GenerateVideo image = %+v, %v", imgTask, err)
	}
	st, err := c.VideoStatus(ctx, "task-1")
	if err != nil {
		t.Fatalf("VideoStatus: %v", err)
	}
	if st.Status != "succeeded" || st.VideoURL != "https://cdn.runway.example/v/task-1.mp4" {
		t.Fatalf("VideoStatus = %+v, want succeeded + video url", st)
	}
	if _, err := c.Chat(ctx, providers.ChatRequest{Model: "x"}); err == nil || !strings.Contains(err.Error(), "video generation only") {
		t.Fatalf("Chat err = %v, want media-only refusal", err)
	}
}

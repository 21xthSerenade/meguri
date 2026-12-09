package openaicompat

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

// TestEmbeddingsAndTranscription proves D4.1: /v1/embeddings and
// /v1/audio/transcriptions are served by the OpenAI-compatible
// client against a fake upstream, not 501s.
func TestEmbeddingsAndTranscription(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/embeddings":
			var body struct {
				Model string   `json:"model"`
				Input []string `json:"input"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Error(err)
			}
			if len(body.Input) != 2 {
				t.Fatalf("input = %v, want 2 items", body.Input)
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"model":"text-embedding-3-small","data":[{"embedding":[0.1,0.2],"index":0},{"embedding":[0.3,0.4],"index":1}],"usage":{"prompt_tokens":4,"total_tokens":4}}`))
		case "/v1/audio/transcriptions":
			if !strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/form-data") {
				t.Fatalf("content-type = %q, want multipart", r.Header.Get("Content-Type"))
			}
			raw, _ := io.ReadAll(r.Body)
			if !strings.Contains(string(raw), "hello-audio") {
				t.Fatal("multipart body does not contain the audio bytes")
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"text":"hello world"}`))
		default:
			t.Fatalf("unexpected path %s", r.URL.Path)
		}
	}))
	defer srv.Close()

	c := New(Config{Name: "fake-openai", BaseURL: srv.URL + "/v1", Keys: []string{"sk-test"}})
	out, err := c.Embed(context.Background(), providers.EmbeddingRequest{Inputs: []string{"a", "b"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Data) != 2 || out.Data[0].Embedding[0] != 0.1 || out.Usage.TotalTokens != 4 {
		t.Fatalf("embeddings = %+v", out)
	}
	tr, err := c.Transcribe(context.Background(), providers.TranscriptionRequest{Audio: []byte("hello-audio"), Filename: "a.mp3"})
	if err != nil {
		t.Fatal(err)
	}
	if tr.Text != "hello world" {
		t.Fatalf("transcription = %q", tr.Text)
	}
}

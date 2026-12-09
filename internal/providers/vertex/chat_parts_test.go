package vertex_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/21xthSerenade/meguri/internal/providers"
	"github.com/21xthSerenade/meguri/internal/providers/vertex"
)

// TestChatImageParts wires an image attachment as a Gemini inlineData
// block in generateContent.
func TestChatImageParts(t *testing.T) {
	var captured []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		captured, _ = io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"candidates": []map[string]any{{"content": map[string]any{"parts": []map[string]any{{"text": "seen it"}}}}},
		})
	}))
	defer srv.Close()
	c := vertex.New(vertex.Config{BaseURL: srv.URL, APIKey: "k"})
	resp, err := c.Chat(context.Background(), providers.ChatRequest{
		Model: "gemini-2.5-flash",
		Messages: []providers.Message{{
			Role:    "user",
			Content: "what is this?\n[Image attached: shot.jpg]",
			Parts: []providers.ContentPart{
				{Type: "text", Text: "what is this?\n[Image attached: shot.jpg]"},
				{Type: "image_url", ImageURL: "data:image/jpeg;base64,/9j/AAAA", Filename: "shot.jpg"},
			},
		}},
	})
	if err != nil {
		t.Fatalf("Chat: %v", err)
	}
	if resp.Content != "seen it" {
		t.Fatalf("content = %q", resp.Content)
	}
	var body struct {
		Contents []struct {
			Role  string `json:"role"`
			Parts []struct {
				Text       string `json:"text"`
				InlineData *struct {
					MimeType string `json:"mimeType"`
					Data     string `json:"data"`
				} `json:"inlineData"`
			} `json:"parts"`
		} `json:"contents"`
	}
	if err := json.Unmarshal(captured, &body); err != nil {
		t.Fatalf("decode captured body: %v\n%s", err, captured)
	}
	if len(body.Contents) != 1 || len(body.Contents[0].Parts) != 2 {
		t.Fatalf("parts = %+v, want 2", body.Contents[0].Parts)
	}
	img := body.Contents[0].Parts[1].InlineData
	if img == nil || img.MimeType != "image/jpeg" || img.Data != "/9j/AAAA" {
		t.Fatalf("inlineData = %+v", img)
	}
}

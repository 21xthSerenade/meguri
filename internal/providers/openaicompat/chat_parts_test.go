package openaicompat_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/21xthSerenade/meguri/internal/providers"
)

// TestChatImageParts wires an image attachment as an OpenAI image_url
// data-URI block: the fake upstream captures the request body and the
// test asserts the content array shape, while a plain message still
// sends the string shape.
func TestChatImageParts(t *testing.T) {
	var captured []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var err error
		captured, err = io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"model":"m1","choices":[{"message":{"content":"seen"}}],"usage":{"prompt_tokens":3,"completion_tokens":4,"total_tokens":7}}`))
	}))
	defer srv.Close()
	c := newTestClient(srv)
	img := providers.Message{
		Role:    "user",
		Content: "what is in this image?\n[Image attached: shot.png]",
		Parts: []providers.ContentPart{
			{Type: "text", Text: "what is in this image?\n[Image attached: shot.png]"},
			{Type: "image_url", ImageURL: "data:image/png;base64,iVBORw0KGgo=", Filename: "shot.png"},
		},
	}
	resp, err := c.Chat(context.Background(), providers.ChatRequest{
		Model: "m1", Messages: []providers.Message{img},
	})
	if err != nil {
		t.Fatalf("Chat: %v", err)
	}
	if resp.Content != "seen" {
		t.Fatalf("content = %q, want seen", resp.Content)
	}
	var body struct {
		Messages []struct {
			Role    string `json:"role"`
			Content []struct {
				Type     string `json:"type"`
				Text     string `json:"text"`
				ImageURL *struct {
					URL string `json:"url"`
				} `json:"image_url"`
			} `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(captured, &body); err != nil {
		t.Fatalf("decode captured body: %v\n%s", err, captured)
	}
	if len(body.Messages) != 1 || len(body.Messages[0].Content) != 2 {
		t.Fatalf("content blocks = %+v, want 2", body.Messages[0].Content)
	}
	if body.Messages[0].Content[0].Type != "text" {
		t.Fatalf("block 0 type = %q, want text", body.Messages[0].Content[0].Type)
	}
	imgBlock := body.Messages[0].Content[1]
	if imgBlock.Type != "image_url" || imgBlock.ImageURL == nil || imgBlock.ImageURL.URL != "data:image/png;base64,iVBORw0KGgo=" {
		t.Fatalf("image block = %+v", imgBlock)
	}
}

// TestChatPlainMessageStaysString pins the old wire shape: a message
// without parts serializes content as a plain string, not an array.
func TestChatPlainMessageStaysString(t *testing.T) {
	var captured []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		captured, _ = io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"model":"m1","choices":[{"message":{"content":"ok"}}],"usage":{}}`))
	}))
	defer srv.Close()
	c := newTestClient(srv)
	if _, err := c.Chat(context.Background(), providers.ChatRequest{
		Model: "m1", Messages: []providers.Message{{Role: "user", Content: "hi"}},
	}); err != nil {
		t.Fatalf("Chat: %v", err)
	}
	var body struct {
		Messages []struct {
			Content string `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(captured, &body); err != nil {
		t.Fatalf("decode captured body: %v\n%s", err, captured)
	}
	if len(body.Messages) != 1 || body.Messages[0].Content != "hi" {
		t.Fatalf("content = %+v, want hi", body.Messages)
	}
}

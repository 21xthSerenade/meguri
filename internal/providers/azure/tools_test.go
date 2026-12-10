package azure_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/21xthSerenade/meguri/internal/providers"
	"github.com/21xthSerenade/meguri/internal/providers/azure"
)

// TestChatWithNativeTools proves Azure OpenAI sends function tools
// natively (same chat-completions wire format as OpenAI) and
// parses the model's tool_calls.
func TestChatWithNativeTools(t *testing.T) {
	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("api-key") != "az-key" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		raw, _ := io.ReadAll(r.Body)
		if err := json.Unmarshal(raw, &gotBody); err != nil {
			t.Fatal(err)
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"model":"gpt-4o","choices":[{"message":{"content":"","tool_calls":[{"id":"call_1","type":"function","function":{"name":"read_file","arguments":"{\"path\":\"index.html\"}"}}]}}],"usage":{"prompt_tokens":10,"completion_tokens":5,"total_tokens":15}}`))
	}))
	defer srv.Close()
	c := azure.New(azure.Config{
		BaseURL: srv.URL + "/openai/deployments/gpt-4o",
		APIKey:  "az-key",
	})
	resp, err := c.Chat(context.Background(), providers.ChatRequest{
		Model: "gpt-4o",
		Messages: []providers.Message{
			{Role: "user", Content: "read the file"},
		},
		Tools: []providers.ToolDef{{
			Name:        "read_file",
			Description: "Read a text file",
			Parameters:  map[string]any{"type": "object", "properties": map[string]any{"path": map[string]any{"type": "string"}}},
		}},
	})
	if err != nil {
		t.Fatalf("Chat: %v", err)
	}
	toolsSent, _ := gotBody["tools"].([]any)
	if len(toolsSent) != 1 {
		t.Fatalf("tools sent = %v, want 1 function tool", gotBody["tools"])
	}
	fn, _ := toolsSent[0].(map[string]any)["function"].(map[string]any)
	if fn["name"] != "read_file" {
		t.Fatalf("tool name = %v, want read_file", fn["name"])
	}
	if gotBody["tool_choice"] != "auto" {
		t.Fatalf("tool_choice = %v, want auto", gotBody["tool_choice"])
	}
	if len(resp.ToolCalls) != 1 {
		t.Fatalf("tool_calls = %+v, want 1", resp.ToolCalls)
	}
	tc := resp.ToolCalls[0]
	if tc.ID != "call_1" || tc.Name != "read_file" {
		t.Fatalf("tool call = %+v, want call_1/read_file", tc)
	}
	if got := tc.Args()["path"]; got != "index.html" {
		t.Fatalf("arguments path = %v, want index.html", got)
	}
}

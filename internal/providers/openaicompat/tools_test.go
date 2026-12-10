package openaicompat_test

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

// TestChatWithNativeTools proves the OpenAI-compatible client sends
// function tools natively, parses the model's tool_calls, and
// round-trips a tool result message (role "tool" + tool_call_id)
// back to the upstream on the next turn.
func TestChatWithNativeTools(t *testing.T) {
	var bodies []map[string]any
	round := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var body map[string]any
		if err := json.Unmarshal(raw, &body); err != nil {
			t.Fatal(err)
		}
		bodies = append(bodies, body)
		round++
		w.Header().Set("Content-Type", "application/json")
		if round == 1 {
			// The model asks for a native tool call.
			w.Write([]byte(`{"model":"m1","choices":[{"message":{"content":"reading first","tool_calls":[{"id":"call_1","type":"function","function":{"name":"read_file","arguments":"{\"path\":\"index.html\"}"}}]}}],"usage":{"prompt_tokens":10,"completion_tokens":5,"total_tokens":15}}`))
			return
		}
		w.Write([]byte(`{"model":"m1","choices":[{"message":{"content":"done"}}],"usage":{"prompt_tokens":12,"completion_tokens":3,"total_tokens":15}}`))
	}))
	defer srv.Close()
	c := newTestClient(srv)

	tools := []providers.ToolDef{{
		Name:        "read_file",
		Description: "Read a text file",
		Parameters:  map[string]any{"type": "object", "properties": map[string]any{"path": map[string]any{"type": "string"}}},
	}}
	resp, err := c.Chat(context.Background(), providers.ChatRequest{
		Model: "m1", Messages: []providers.Message{{Role: "user", Content: "read the file"}},
		Tools: tools,
	})
	if err != nil {
		t.Fatalf("Chat: %v", err)
	}
	// Round 1: the tools were sent natively.
	if len(bodies) != 1 {
		t.Fatalf("requests = %d, want 1", len(bodies))
	}
	toolsSent, _ := bodies[0]["tools"].([]any)
	if len(toolsSent) != 1 {
		t.Fatalf("tools sent = %v, want 1 function tool", bodies[0]["tools"])
	}
	fn, _ := toolsSent[0].(map[string]any)["function"].(map[string]any)
	if fn["name"] != "read_file" {
		t.Fatalf("tool name = %v, want read_file", fn["name"])
	}
	if bodies[0]["tool_choice"] != "auto" {
		t.Fatalf("tool_choice = %v, want auto", bodies[0]["tool_choice"])
	}
	// Round 1: the native tool_call was parsed.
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
	if resp.Content != "reading first" {
		t.Fatalf("content = %q, want the text that came with the call", resp.Content)
	}
	// Round 2: the tool result goes back as a tool message.
	resp2, err := c.Chat(context.Background(), providers.ChatRequest{
		Model: "m1",
		Messages: []providers.Message{
			{Role: "user", Content: "read the file"},
			{Role: "assistant", Content: "reading first", ToolCalls: resp.ToolCalls},
			{Role: "tool", ToolCallID: "call_1", Content: "<h1>hi</h1>"},
		},
		Tools: tools,
	})
	if err != nil {
		t.Fatalf("Chat round 2: %v", err)
	}
	if resp2.Content != "done" {
		t.Fatalf("round 2 content = %q, want done", resp2.Content)
	}
	if len(bodies) != 2 {
		t.Fatalf("requests = %d, want 2", len(bodies))
	}
	msgs, _ := bodies[1]["messages"].([]any)
	if len(msgs) != 3 {
		t.Fatalf("round 2 messages = %d, want 3", len(msgs))
	}
	toolMsg, _ := msgs[2].(map[string]any)
	if toolMsg["role"] != "tool" || toolMsg["tool_call_id"] != "call_1" || toolMsg["content"] != "<h1>hi</h1>" {
		t.Fatalf("tool message = %v, want role tool / call_1 / content", toolMsg)
	}
	assistantMsg, _ := msgs[1].(map[string]any)
	calls, _ := assistantMsg["tool_calls"].([]any)
	if len(calls) != 1 {
		t.Fatalf("assistant tool_calls = %v, want 1", assistantMsg["tool_calls"])
	}
	callFn, _ := calls[0].(map[string]any)["function"].(map[string]any)
	if callFn["name"] != "read_file" {
		t.Fatalf("assistant tool call = %v, want read_file", callFn)
	}
}

// TestChatStreamRejectsTools proves the streaming path fails honestly
// when tools are requested instead of silently dropping them.
func TestChatStreamRejectsTools(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.Write([]byte("data: [DONE]\n"))
	}))
	defer srv.Close()
	c := newTestClient(srv)
	err := c.ChatStream(context.Background(), providers.ChatRequest{
		Model: "m1",
		Tools: []providers.ToolDef{{Name: "read_file"}},
	}, func(ch providers.StreamChunk) error { return nil })
	if !providers.IsToolsUnsupported(err) {
		t.Fatalf("err = %v, want ErrToolsUnsupported", err)
	}
}

// TestChatWithoutToolsSendsNoTools proves a plain chat never sends a
// tools field (no behaviour change for non-agent chats).
func TestChatWithoutToolsSendsNoTools(t *testing.T) {
	var body map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &body)
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"model":"m1","choices":[{"message":{"content":"hello"}}],"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`))
	}))
	defer srv.Close()
	c := newTestClient(srv)
	resp, err := c.Chat(context.Background(), providers.ChatRequest{
		Model: "m1", Messages: []providers.Message{{Role: "user", Content: "hi"}},
	})
	if err != nil {
		t.Fatalf("Chat: %v", err)
	}
	if resp.Content != "hello" {
		t.Fatalf("content = %q", resp.Content)
	}
	if _, ok := body["tools"]; ok {
		t.Fatalf("plain chat sent tools: %v", body["tools"])
	}
	if _, ok := body["tool_choice"]; ok {
		t.Fatalf("plain chat sent tool_choice: %v", body["tool_choice"])
	}
	if len(resp.ToolCalls) != 0 {
		t.Fatalf("tool_calls = %+v, want none", resp.ToolCalls)
	}
}

// TestToolCallJSONRoundTrip proves a parsed tool call marshals back
// to the OpenAI wire shape (used for the assistant message that
// carries the calls into the next turn).
func TestToolCallJSONRoundTrip(t *testing.T) {
	tc := providers.ToolCall{ID: "call_9", Name: "write_file", Arguments: `{"path":"a.html","content":"x"}`}
	raw, err := json.Marshal(tc)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"type":"function"`) || !strings.Contains(string(raw), `"name":"write_file"`) {
		t.Fatalf("marshalled = %s, want OpenAI wire shape", raw)
	}
	var back providers.ToolCall
	if err := json.Unmarshal(raw, &back); err != nil {
		t.Fatal(err)
	}
	if back != tc {
		t.Fatalf("round-trip = %+v, want %+v", back, tc)
	}
}

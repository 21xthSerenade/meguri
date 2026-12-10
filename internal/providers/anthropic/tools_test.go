package anthropic

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/21xthSerenade/meguri/internal/providers"
)

// TestChatWithNativeTools proves the Anthropic client sends tools
// natively (input_schema), parses the model's tool_use blocks, and
// round-trips a tool result (tool_result block) back on the next turn.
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
			w.Write([]byte(`{"model":"claude-sonnet-4-5","content":[{"type":"text","text":"reading first"},{"type":"tool_use","id":"toolu_1","name":"read_file","input":{"path":"index.html"}}],"usage":{"input_tokens":10,"output_tokens":5}}`))
			return
		}
		w.Write([]byte(`{"model":"claude-sonnet-4-5","content":[{"type":"text","text":"done"}],"usage":{"input_tokens":12,"output_tokens":3}}`))
	}))
	defer srv.Close()
	client := newClient(srv.URL, []string{"k"}, providers.Config{})
	client.SetHTTP(srv.Client())
	p := &Provider{providers.NewBase(Metadata, StaticModels, client)}

	tools := []providers.ToolDef{{
		Name:        "read_file",
		Description: "Read a text file",
		Parameters:  map[string]any{"type": "object", "properties": map[string]any{"path": map[string]any{"type": "string"}}},
	}}
	resp, err := p.Chat(context.Background(), providers.ChatRequest{
		Model: "claude-sonnet-4-5", Messages: []providers.Message{{Role: "user", Content: "read the file"}},
		Tools: tools,
	})
	if err != nil {
		t.Fatalf("Chat: %v", err)
	}
	if len(bodies) != 1 {
		t.Fatalf("requests = %d, want 1", len(bodies))
	}
	toolsSent, _ := bodies[0]["tools"].([]any)
	if len(toolsSent) != 1 {
		t.Fatalf("tools sent = %v, want 1 Anthropic tool", bodies[0]["tools"])
	}
	tool, _ := toolsSent[0].(map[string]any)
	if tool["name"] != "read_file" {
		t.Fatalf("tool name = %v, want read_file", tool["name"])
	}
	if _, ok := tool["input_schema"]; !ok {
		t.Fatalf("tool has no input_schema: %v", tool)
	}
	if len(resp.ToolCalls) != 1 {
		t.Fatalf("tool_calls = %+v, want 1", resp.ToolCalls)
	}
	tc := resp.ToolCalls[0]
	if tc.ID != "toolu_1" || tc.Name != "read_file" {
		t.Fatalf("tool call = %+v, want toolu_1/read_file", tc)
	}
	if got := tc.Args()["path"]; got != "index.html" {
		t.Fatalf("arguments path = %v, want index.html", got)
	}
	if resp.Content != "reading first" {
		t.Fatalf("content = %q, want the text that came with the call", resp.Content)
	}
	// Round 2: the tool result goes back as a tool_result block in
	// a user turn, and the assistant turn carries the tool_use.
	resp2, err := p.Chat(context.Background(), providers.ChatRequest{
		Model: "claude-sonnet-4-5",
		Messages: []providers.Message{
			{Role: "user", Content: "read the file"},
			{Role: "assistant", Content: "reading first", ToolCalls: resp.ToolCalls},
			{Role: "tool", ToolCallID: "toolu_1", Content: "<h1>hi</h1>"},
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
	if toolMsg["role"] != "user" {
		t.Fatalf("tool result role = %v, want user (Anthropic tool_result)", toolMsg["role"])
	}
	blocks, _ := toolMsg["content"].([]any)
	if len(blocks) != 1 {
		t.Fatalf("tool result blocks = %v, want 1", toolMsg["content"])
	}
	block, _ := blocks[0].(map[string]any)
	if block["type"] != "tool_result" || block["tool_use_id"] != "toolu_1" || block["content"] != "<h1>hi</h1>" {
		t.Fatalf("tool result block = %v, want tool_result/toolu_1/content", block)
	}
	assistantMsg, _ := msgs[1].(map[string]any)
	assistantBlocks, _ := assistantMsg["content"].([]any)
	if len(assistantBlocks) != 2 {
		t.Fatalf("assistant blocks = %v, want text + tool_use", assistantMsg["content"])
	}
	useBlock, _ := assistantBlocks[1].(map[string]any)
	if useBlock["type"] != "tool_use" || useBlock["id"] != "toolu_1" || useBlock["name"] != "read_file" {
		t.Fatalf("tool_use block = %v, want tool_use/toolu_1/read_file", useBlock)
	}
}

// TestChatStreamRejectsTools proves the streaming path fails honestly
// when tools are requested instead of silently dropping them.
func TestChatStreamRejectsTools(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.Write([]byte("data: {\"type\":\"message_stop\"}\n\n"))
	}))
	defer srv.Close()
	client := newClient(srv.URL, []string{"k"}, providers.Config{})
	client.SetHTTP(srv.Client())
	p := &Provider{providers.NewBase(Metadata, StaticModels, client)}
	err := p.ChatStream(context.Background(), providers.ChatRequest{
		Model: "claude-sonnet-4-5",
		Tools: []providers.ToolDef{{Name: "read_file"}},
	}, func(ch providers.StreamChunk) error { return nil })
	if !providers.IsToolsUnsupported(err) {
		t.Fatalf("err = %v, want ErrToolsUnsupported", err)
	}
}

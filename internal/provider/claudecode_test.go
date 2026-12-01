package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// mockAnthropicUpstream records what the Claude Code provider sent.
type mockAnthropicUpstream struct {
	t           *testing.T
	lastAuth    string
	lastBeta    string
	lastUA      string
	lastSystem  string
	lastModel   string
	lastStream  bool
	failWith    int
	streamDelta string
}

func (m *mockAnthropicUpstream) handler(w http.ResponseWriter, r *http.Request) {
	m.lastAuth = r.Header.Get("Authorization")
	m.lastBeta = r.Header.Get("anthropic-beta")
	m.lastUA = r.Header.Get("User-Agent")
	var body struct {
		Model    string `json:"model"`
		System   string `json:"system"`
		Stream   bool   `json:"stream"`
		Messages []struct {
			Role    string `json:"role"`
			Content string `json:"content"`
		} `json:"messages"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	m.lastSystem = body.System
	m.lastModel = body.Model
	m.lastStream = body.Stream
	if m.failWith > 0 {
		w.WriteHeader(m.failWith)
		_, _ = w.Write([]byte(`{"error":{"message":"boom"}}`))
		return
	}
	if body.Stream {
		w.Header().Set("Content-Type", "text/event-stream")
		delta := m.streamDelta
		if delta == "" {
			delta = "hello"
		}
		fmt.Fprintf(w, "data: {\"type\":\"content_block_delta\",\"delta\":{\"type\":\"text_delta\",\"text\":%q}}\n\n", delta)
		_, _ = w.Write([]byte("data: {\"type\":\"message_stop\"}\n\n"))
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write([]byte(`{"model":"cc/claude-opus-5-5","content":[{"type":"text","text":"hello from claude"}],"usage":{"input_tokens":5,"output_tokens":7}}`))
}

func TestClaudeCodeChatHeaders(t *testing.T) {
	mock := &mockAnthropicUpstream{t: t}
	srv := httptest.NewServer(http.HandlerFunc(mock.handler))
	defer srv.Close()

	p := NewClaudeCode("claude-code", srv.URL, func(context.Context) (string, error) {
		return "oauth-token-123", nil
	}, nil)
	if ms := p.Models(); len(ms) != 3 || ms[0] != "cc/claude-opus-5-5" {
		t.Fatalf("Models = %v", ms)
	}
	resp, err := p.Chat(context.Background(), ChatRequest{
		Model:    "cc/claude-opus-5-5",
		Messages: []Message{{Role: "user", Content: "hi"}},
	})
	if err != nil {
		t.Fatalf("Chat: %v", err)
	}
	if resp.Content != "hello from claude" || resp.Model != "cc/claude-opus-5-5" {
		t.Fatalf("resp = %+v", resp)
	}
	if mock.lastAuth != "Bearer oauth-token-123" {
		t.Fatalf("Authorization = %q", mock.lastAuth)
	}
	if !strings.Contains(mock.lastBeta, "oauth-2025-04-20") {
		t.Fatalf("anthropic-beta = %q, must contain oauth-2025-04-20", mock.lastBeta)
	}
	if !strings.HasPrefix(mock.lastUA, "claude-cli/") {
		t.Fatalf("User-Agent = %q", mock.lastUA)
	}
	if !strings.HasPrefix(mock.lastSystem, claudeCodeSystemPrefix) {
		t.Fatalf("system = %q, must start with the Claude Code identity line", mock.lastSystem)
	}
	if mock.lastModel != "cc/claude-opus-5-5" {
		t.Fatalf("model = %q", mock.lastModel)
	}
	// A user system message is kept, after the identity line.
	if _, err := p.Chat(context.Background(), ChatRequest{
		Model: "cc/claude-opus-5-5",
		Messages: []Message{
			{Role: "system", Content: "Be brief."},
			{Role: "user", Content: "hi"},
		},
	}); err != nil {
		t.Fatalf("Chat with system: %v", err)
	}
	if !strings.Contains(mock.lastSystem, "Be brief.") || !strings.HasPrefix(mock.lastSystem, claudeCodeSystemPrefix) {
		t.Fatalf("system with user prompt = %q", mock.lastSystem)
	}
}

func TestClaudeCodeChatStream(t *testing.T) {
	mock := &mockAnthropicUpstream{t: t, streamDelta: "streamed"}
	srv := httptest.NewServer(http.HandlerFunc(mock.handler))
	defer srv.Close()

	p := NewClaudeCode("claude-code", srv.URL, func(context.Context) (string, error) {
		return "oauth-token-123", nil
	}, nil)
	var got string
	var done bool
	err := p.ChatStream(context.Background(), ChatRequest{
		Model:    "cc/claude-opus-5-5",
		Messages: []Message{{Role: "user", Content: "hi"}},
		Stream:   true,
	}, func(c StreamChunk) error {
		got += c.Content
		if c.Done {
			done = true
		}
		return nil
	})
	if err != nil || got != "streamed" || !done {
		t.Fatalf("ChatStream: got = %q done = %v err = %v", got, done, err)
	}
	if !mock.lastStream {
		t.Fatal("stream flag not sent")
	}
}

func TestClaudeCodeDisabledModels(t *testing.T) {
	p := NewClaudeCode("claude-code", "", func(context.Context) (string, error) {
		return "tok", nil
	}, []string{"cc/claude-opus-5"})
	if ms := p.Models(); len(ms) != 2 || ms[0] != "cc/claude-opus-5-5" || ms[1] != "cc/claude-fable-5-2" {
		t.Fatalf("Models with one disabled = %v", ms)
	}
	p.SetDisabled([]string{"cc/claude-opus-5-5", "cc/claude-opus-5", "cc/claude-fable-5-2"})
	if ms := p.Models(); len(ms) != 0 {
		t.Fatalf("Models with all disabled = %v", ms)
	}
}

func TestClaudeCodeNoToken(t *testing.T) {
	p := NewClaudeCode("claude-code", "http://127.0.0.1:1", func(context.Context) (string, error) {
		return "", fmt.Errorf("no claude-code connection yet — connect your account first")
	}, nil)
	_, err := p.Chat(context.Background(), ChatRequest{
		Model:    "cc/claude-opus-5-5",
		Messages: []Message{{Role: "user", Content: "hi"}},
	})
	if err == nil || !strings.Contains(err.Error(), "no claude-code connection") {
		t.Fatalf("Chat without a connection: err = %v", err)
	}
}

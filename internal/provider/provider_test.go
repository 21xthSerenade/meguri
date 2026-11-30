package provider

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

// mockOpenAIUpstream is a fake OpenAI-compatible server. It records the
// last request it saw and answers from canned behaviour.
type mockOpenAIUpstream struct {
	t            *testing.T
	lastAuth     []string
	lastBody     map[string]any
	failWith     int // if > 0, answer every request with this status
	streamChunks []string
}

func (m *mockOpenAIUpstream) handler(w http.ResponseWriter, r *http.Request) {
	m.lastAuth = append(m.lastAuth, r.Header.Get("Authorization"))
	var body map[string]any
	_ = json.NewDecoder(r.Body).Decode(&body)
	m.lastBody = body
	if m.failWith > 0 {
		w.WriteHeader(m.failWith)
		_, _ = w.Write([]byte(`{"error":{"message":"boom"}}`))
		return
	}
	if body["stream"] == true {
		w.Header().Set("Content-Type", "text/event-stream")
		for _, c := range m.streamChunks {
			_, _ = w.Write([]byte("data: " + c + "\n\n"))
		}
		_, _ = w.Write([]byte("data: [DONE]\n\n"))
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write([]byte(`{"model":"test-model","choices":[{"message":{"content":"hello from mock"}}],"usage":{"prompt_tokens":3,"completion_tokens":4,"total_tokens":7}}`))
}

func floatPtr(f float64) *float64 { return &f }

func TestOpenAIChatMapping(t *testing.T) {
	mock := &mockOpenAIUpstream{t: t}
	srv := httptest.NewServer(http.HandlerFunc(mock.handler))
	defer srv.Close()

	p := NewOpenAICompatible("openai", srv.URL, []string{"sk-test"}, []string{"test-model"})
	resp, err := p.Chat(context.Background(), ChatRequest{
		Model:       "test-model",
		Messages:    []Message{{Role: "user", Content: "hi"}},
		Temperature: floatPtr(0.5),
	})
	if err != nil {
		t.Fatalf("Chat: %v", err)
	}
	if resp.Content != "hello from mock" {
		t.Fatalf("content = %q", resp.Content)
	}
	if resp.Usage.TotalTokens != 7 {
		t.Fatalf("usage = %+v", resp.Usage)
	}
	if mock.lastBody["model"] != "test-model" || mock.lastBody["temperature"] != 0.5 {
		t.Fatalf("upstream body = %v", mock.lastBody)
	}
	msgs, _ := mock.lastBody["messages"].([]any)
	if len(msgs) != 1 {
		t.Fatalf("upstream messages = %v", mock.lastBody["messages"])
	}
}

func TestOpenAIChatStream(t *testing.T) {
	mock := &mockOpenAIUpstream{t: t, streamChunks: []string{
		`{"choices":[{"delta":{"content":"hel"}}]}`,
		`{"choices":[{"delta":{"content":"lo"}}]}`,
		`{"choices":[{"delta":{},"finish_reason":"stop"}]}`,
	}}
	srv := httptest.NewServer(http.HandlerFunc(mock.handler))
	defer srv.Close()

	p := NewOpenAICompatible("openai", srv.URL, []string{"sk-test"}, []string{"test-model"})
	var got string
	var done bool
	err := p.ChatStream(context.Background(), ChatRequest{
		Model: "test-model", Messages: []Message{{Role: "user", Content: "hi"}},
	}, func(c StreamChunk) error {
		got += c.Content
		if c.Done {
			done = true
		}
		return nil
	})
	if err != nil {
		t.Fatalf("ChatStream: %v", err)
	}
	if got != "hello" || !done {
		t.Fatalf("got %q done=%v", got, done)
	}
}

func TestKeyRoundRobin(t *testing.T) {
	mock := &mockOpenAIUpstream{t: t}
	srv := httptest.NewServer(http.HandlerFunc(mock.handler))
	defer srv.Close()

	p := NewOpenAICompatible("openai", srv.URL, []string{"sk-one", "sk-two"}, []string{"m"})
	ctx := context.Background()
	for range 3 {
		if _, err := p.Chat(ctx, ChatRequest{Model: "m", Messages: []Message{{Role: "user", Content: "x"}}}); err != nil {
			t.Fatalf("Chat: %v", err)
		}
	}
	want := []string{"Bearer sk-one", "Bearer sk-two", "Bearer sk-one"}
	for i, w := range want {
		if mock.lastAuth[i] != w {
			t.Fatalf("call %d auth = %q, want %q", i, mock.lastAuth[i], w)
		}
	}
}

func TestStatusErrorRetryable(t *testing.T) {
	for _, tc := range []struct {
		code int
		want bool
	}{
		{429, true}, {500, true}, {503, true}, {0, true},
		{401, true}, {403, true},
		{400, false}, {404, false},
	} {
		se := &StatusError{StatusCode: tc.code, Body: "x"}
		if se.Retryable() != tc.want {
			t.Fatalf("status %d retryable = %v, want %v", tc.code, se.Retryable(), tc.want)
		}
		if IsRetryable(se) != tc.want {
			t.Fatalf("IsRetryable(%d) = %v, want %v", tc.code, IsRetryable(se), tc.want)
		}
	}
}

func TestOpenAIUpstreamError(t *testing.T) {
	mock := &mockOpenAIUpstream{t: t, failWith: 429}
	srv := httptest.NewServer(http.HandlerFunc(mock.handler))
	defer srv.Close()

	p := NewOpenAICompatible("openai", srv.URL, []string{"sk-test"}, []string{"m"})
	_, err := p.Chat(context.Background(), ChatRequest{Model: "m", Messages: []Message{{Role: "user", Content: "x"}}})
	if err == nil {
		t.Fatalf("expected error")
	}
	if StatusCodeOf(err) != 429 || !IsRetryable(err) {
		t.Fatalf("err = %v", err)
	}
}

// --- Anthropic ---

func TestAnthropicChatMapping(t *testing.T) {
	var gotBody map[string]any
	var gotKey, gotVersion string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotKey = r.Header.Get("x-api-key")
		gotVersion = r.Header.Get("anthropic-version")
		_ = json.NewDecoder(r.Body).Decode(&gotBody)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"model":"claude-x","content":[{"type":"text","text":"anthropic says hi"}],"usage":{"input_tokens":5,"output_tokens":6}}`))
	}))
	defer srv.Close()

	p := NewAnthropic("anthropic", srv.URL, []string{"sk-ant-test"}, []string{"claude-x"})
	resp, err := p.Chat(context.Background(), ChatRequest{
		Model:    "claude-x",
		Messages: []Message{{Role: "system", Content: "be brief"}, {Role: "user", Content: "hi"}},
	})
	if err != nil {
		t.Fatalf("Chat: %v", err)
	}
	if resp.Content != "anthropic says hi" {
		t.Fatalf("content = %q", resp.Content)
	}
	if resp.Usage.TotalTokens != 11 {
		t.Fatalf("usage = %+v", resp.Usage)
	}
	if gotKey != "sk-ant-test" || gotVersion != "2023-06-01" {
		t.Fatalf("headers: key=%q version=%q", gotKey, gotVersion)
	}
	if gotBody["system"] != "be brief" {
		t.Fatalf("system not extracted: %v", gotBody)
	}
	if gotBody["max_tokens"] != float64(1024) {
		t.Fatalf("default max_tokens = %v", gotBody["max_tokens"])
	}
	msgs, _ := gotBody["messages"].([]any)
	if len(msgs) != 1 {
		t.Fatalf("messages should exclude system, got %v", gotBody["messages"])
	}
}

func TestAnthropicChatStream(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"delta\":{\"type\":\"text_delta\",\"text\":\"hel\"}}\n\n"))
		_, _ = w.Write([]byte("event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"delta\":{\"type\":\"text_delta\",\"text\":\"lo\"}}\n\n"))
		_, _ = w.Write([]byte("event: message_delta\ndata: {\"type\":\"message_delta\",\"usage\":{\"input_tokens\":2,\"output_tokens\":3}}\n\n"))
		_, _ = w.Write([]byte("event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n"))
	}))
	defer srv.Close()

	p := NewAnthropic("anthropic", srv.URL, []string{"sk-ant-test"}, []string{"claude-x"})
	var got string
	var done bool
	var tokens int
	err := p.ChatStream(context.Background(), ChatRequest{
		Model: "claude-x", Messages: []Message{{Role: "user", Content: "hi"}},
	}, func(c StreamChunk) error {
		got += c.Content
		if c.Done {
			done = true
		}
		if c.Usage != nil {
			tokens = c.Usage.TotalTokens
		}
		return nil
	})
	if err != nil {
		t.Fatalf("ChatStream: %v", err)
	}
	if got != "hello" || !done || tokens != 5 {
		t.Fatalf("got %q done=%v tokens=%d", got, done, tokens)
	}
}

func TestSplitSystem(t *testing.T) {
	sys, rest := splitSystem([]Message{
		{Role: "system", Content: "a"},
		{Role: "user", Content: "hi"},
		{Role: "system", Content: "b"},
	})
	if sys != "a\nb" || len(rest) != 1 || rest[0].Role != "user" {
		t.Fatalf("sys=%q rest=%v", sys, rest)
	}
}

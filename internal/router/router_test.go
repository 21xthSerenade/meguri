package router

import (
	"context"
	"errors"
	"testing"

	"github.com/21xthSerenade/meguri/internal/provider"
)

// stubProvider is a fake upstream for router tests.
type stubProvider struct {
	name   string
	models []string
	chat   func(provider.ChatRequest) (provider.ChatResponse, error)
	stream func(provider.ChatRequest, func(provider.StreamChunk) error) error
}

func (s *stubProvider) Name() string     { return s.name }
func (s *stubProvider) Models() []string { return s.models }
func (s *stubProvider) Chat(_ context.Context, req provider.ChatRequest) (provider.ChatResponse, error) {
	return s.chat(req)
}
func (s *stubProvider) ChatStream(_ context.Context, req provider.ChatRequest, fn func(provider.StreamChunk) error) error {
	return s.stream(req, fn)
}

func okResp(content string) (provider.ChatResponse, error) {
	return provider.ChatResponse{Content: content, Provider: "stub"}, nil
}

func chatOK(_ provider.ChatRequest) (provider.ChatResponse, error) {
	return okResp("ok")
}

func TestChatFailover(t *testing.T) {
	calls := 0
	first := &stubProvider{
		name: "first", models: []string{"m"},
		chat: func(provider.ChatRequest) (provider.ChatResponse, error) {
			calls++
			return provider.ChatResponse{}, &provider.StatusError{StatusCode: 429, Body: "slow down"}
		},
	}
	second := &stubProvider{
		name: "second", models: []string{"m"},
		chat: func(provider.ChatRequest) (provider.ChatResponse, error) {
			calls++
			return okResp("second wins")
		},
	}
	var attempts []Attempt
	r := New([]provider.Provider{first, second}, []string{"first", "second"}, map[string][]string{"auto": {"first", "second"}})
	r.OnAttempt = func(a Attempt) { attempts = append(attempts, a) }

	resp, err := r.Chat(context.Background(), "auto", provider.ChatRequest{Messages: []provider.Message{{Role: "user", Content: "hi"}}})
	if err != nil {
		t.Fatalf("Chat: %v", err)
	}
	if resp.Content != "second wins" || calls != 2 {
		t.Fatalf("resp=%q calls=%d", resp.Content, calls)
	}
	if len(attempts) != 2 || attempts[0].Status != "error" || attempts[1].Status != "ok" {
		t.Fatalf("attempts = %+v", attempts)
	}
	if attempts[0].StatusCode != 429 {
		t.Fatalf("first attempt status = %d", attempts[0].StatusCode)
	}
}

func TestChatNonRetryableFailsFast(t *testing.T) {
	calls := 0
	first := &stubProvider{
		name: "first", models: []string{"m"},
		chat: func(provider.ChatRequest) (provider.ChatResponse, error) {
			calls++
			return provider.ChatResponse{}, &provider.StatusError{StatusCode: 400, Body: "bad request"}
		},
	}
	second := &stubProvider{
		name: "second", models: []string{"m"},
		chat: func(provider.ChatRequest) (provider.ChatResponse, error) {
			calls++
			return okResp("should not reach")
		},
	}
	r := New([]provider.Provider{first, second}, []string{"first", "second"}, nil)
	if _, err := r.Chat(context.Background(), "m", provider.ChatRequest{}); err == nil {
		t.Fatalf("expected error")
	}
	if calls != 1 {
		t.Fatalf("calls = %d, want 1 (fail fast)", calls)
	}
}

func TestChatAuthErrorFailsOver(t *testing.T) {
	calls := 0
	first := &stubProvider{
		name: "first", models: []string{"m"},
		chat: func(provider.ChatRequest) (provider.ChatResponse, error) {
			calls++
			return provider.ChatResponse{}, &provider.StatusError{StatusCode: 401, Body: "invalid api key"}
		},
	}
	second := &stubProvider{
		name: "second", models: []string{"m"},
		chat: func(provider.ChatRequest) (provider.ChatResponse, error) {
			calls++
			return okResp("second wins")
		},
	}
	var attempts []Attempt
	r := New([]provider.Provider{first, second}, []string{"first", "second"}, nil)
	r.OnAttempt = func(a Attempt) { attempts = append(attempts, a) }

	resp, err := r.Chat(context.Background(), "m", provider.ChatRequest{})
	if err != nil {
		t.Fatalf("Chat: %v", err)
	}
	if resp.Content != "second wins" || calls != 2 {
		t.Fatalf("resp=%q calls=%d", resp.Content, calls)
	}
	if len(attempts) != 2 || attempts[0].StatusCode != 401 || attempts[1].Status != "ok" {
		t.Fatalf("attempts = %+v", attempts)
	}
}

func TestChatAliasUsesConcreteModel(t *testing.T) {
	var gotModel string
	first := &stubProvider{
		name: "first", models: []string{"m1", "m2"},
		chat: func(req provider.ChatRequest) (provider.ChatResponse, error) {
			gotModel = req.Model
			return okResp("ok")
		},
	}
	r := New([]provider.Provider{first}, []string{"first"}, map[string][]string{"auto": {"first"}})
	if _, err := r.Chat(context.Background(), "auto", provider.ChatRequest{}); err != nil {
		t.Fatalf("Chat: %v", err)
	}
	// The alias must never reach the upstream: the provider gets its
	// first configured model instead.
	if gotModel != "m1" {
		t.Fatalf("upstream got model %q, want %q", gotModel, "m1")
	}
}

func TestChatUnknownModel(t *testing.T) {
	r := New([]provider.Provider{
		&stubProvider{name: "only", models: []string{"m"}, chat: chatOK},
	}, []string{"only"}, nil)
	_, err := r.Chat(context.Background(), "nope", provider.ChatRequest{})
	if !errors.Is(err, ErrUnknownModel) {
		t.Fatalf("err = %v, want ErrUnknownModel", err)
	}
}

func TestChatStreamFailover(t *testing.T) {
	first := &stubProvider{
		name: "first", models: []string{"m"},
		stream: func(provider.ChatRequest, func(provider.StreamChunk) error) error {
			return &provider.StatusError{StatusCode: 503, Body: "down"}
		},
	}
	second := &stubProvider{
		name: "second", models: []string{"m"},
		stream: func(_ provider.ChatRequest, fn func(provider.StreamChunk) error) error {
			_ = fn(provider.StreamChunk{Content: "streamed"})
			_ = fn(provider.StreamChunk{Done: true})
			return nil
		},
	}
	r := New([]provider.Provider{first, second}, []string{"first", "second"}, map[string][]string{"auto": {"first", "second"}})
	var got string
	var gotModel string
	name, err := r.ChatStream(context.Background(), "auto", provider.ChatRequest{}, func(c provider.StreamChunk) error {
		got += c.Content
		if c.Model != "" {
			gotModel = c.Model
		}
		return nil
	})
	if err != nil {
		t.Fatalf("ChatStream: %v", err)
	}
	if got != "streamed" || name != "second" {
		t.Fatalf("got %q from %q", got, name)
	}
	if gotModel != "m" {
		t.Fatalf("stream chunk model = %q, want %q", gotModel, "m")
	}
}

func TestModelsListsInOrder(t *testing.T) {
	r := New([]provider.Provider{
		&stubProvider{name: "b", models: []string{"mb"}, chat: chatOK},
		&stubProvider{name: "a", models: []string{"ma1", "ma2"}, chat: chatOK},
	}, []string{"a", "b"}, nil)
	got := r.Models()
	if len(got) != 3 || got[0].ID != "ma1" || got[1].ID != "ma2" || got[2].ID != "mb" {
		t.Fatalf("models = %+v", got)
	}
}

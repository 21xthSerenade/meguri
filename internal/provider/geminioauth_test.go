package provider

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type fakeTokenSource struct {
	token string
	err   error
	calls int
}

func (f *fakeTokenSource) AccessToken(ctx context.Context, provider string) (string, error) {
	f.calls++
	if f.err != nil {
		return "", f.err
	}
	return f.token, nil
}

func TestGeminiOAuthDisabledModels(t *testing.T) {
	p := NewOpenAICompatible("gemini", "http://127.0.0.1:1", nil, []string{"a", "b", "c"})
	p.SetDisabled([]string{"b"})
	if ms := p.Models(); len(ms) != 2 || ms[0] != "a" || ms[1] != "c" {
		t.Fatalf("Models with one disabled = %v", ms)
	}
	// A fresh discovery still hides the disabled model.
	p.SetModels([]string{"a", "b", "d"})
	if ms := p.Models(); len(ms) != 2 || ms[0] != "a" || ms[1] != "d" {
		t.Fatalf("Models after rediscovery = %v", ms)
	}
}

func TestGeminiOAuthKeyFuncCyclesKeysAndToken(t *testing.T) {
	src := &fakeTokenSource{token: "oauth-tok"}
	fn := GeminiOAuthKeyFunc(src, []string{"key-1", "key-2"})
	got := []string{}
	for i := 0; i < 6; i++ {
		k, err := fn(context.Background())
		if err != nil {
			t.Fatalf("call %d: %v", i, err)
		}
		got = append(got, k)
	}
	want := []string{"key-1", "key-2", "oauth-tok", "key-1", "key-2", "oauth-tok"}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("cycle = %v, want %v", got, want)
		}
	}
	if src.calls != 2 {
		t.Fatalf("token source called %d times, want 2", src.calls)
	}
}

func TestGeminiOAuthKeyFuncNoKeys(t *testing.T) {
	src := &fakeTokenSource{token: "oauth-tok"}
	fn := GeminiOAuthKeyFunc(src, nil)
	for i := 0; i < 3; i++ {
		k, err := fn(context.Background())
		if err != nil || k != "oauth-tok" {
			t.Fatalf("call %d = %q, %v", i, k, err)
		}
	}
}

func TestGeminiOAuthKeyFuncNoConnection(t *testing.T) {
	src := &fakeTokenSource{err: fmt.Errorf("no gemini connection yet — connect your account first")}
	fn := GeminiOAuthKeyFunc(src, nil)
	if _, err := fn(context.Background()); err == nil || !strings.Contains(err.Error(), "no gemini connection") {
		t.Fatalf("err = %v", err)
	}
}

func TestGeminiOAuthChatAndDiscovery(t *testing.T) {
	// A mock Gemini upstream: it only answers when the Bearer token is
	// the OAuth one, so a key would fail here by design.
	var sawAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sawAuth = r.Header.Get("Authorization")
		if sawAuth != "Bearer oauth-tok" {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":{"message":"invalid key"}}`))
			return
		}
		switch r.URL.Path {
		case "/models":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"data":[{"id":"gemini-2.5-flash"},{"id":"gemini-2.0-flash"}]}`))
		case "/chat/completions":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"model":"gemini-2.5-flash","choices":[{"message":{"content":"hello from gemini"}}],"usage":{"prompt_tokens":3,"completion_tokens":4,"total_tokens":7}}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	src := &fakeTokenSource{token: "oauth-tok"}
	p := NewGeminiOAuth("gemini", srv.URL, GeminiOAuthKeyFunc(src, nil))
	models, err := p.DiscoverModels(context.Background())
	if err != nil {
		t.Fatalf("DiscoverModels: %v", err)
	}
	if len(models) != 2 || models[0] != "gemini-2.5-flash" {
		t.Fatalf("discovered = %v", models)
	}
	resp, err := p.Chat(context.Background(), ChatRequest{
		Model:    "gemini-2.5-flash",
		Messages: []Message{{Role: "user", Content: "hi"}},
	})
	if err != nil {
		t.Fatalf("Chat: %v", err)
	}
	if resp.Content != "hello from gemini" || resp.Usage.TotalTokens != 7 {
		t.Fatalf("resp = %+v", resp)
	}
	if sawAuth != "Bearer oauth-tok" {
		t.Fatalf("last auth = %q", sawAuth)
	}
}

func TestGeminiOAuthChatWithoutConnection(t *testing.T) {
	src := &fakeTokenSource{err: fmt.Errorf("no gemini connection yet — connect your account first")}
	p := NewGeminiOAuth("gemini", "http://127.0.0.1:1", GeminiOAuthKeyFunc(src, nil))
	if _, err := p.Chat(context.Background(), ChatRequest{
		Model:    "gemini-2.5-flash",
		Messages: []Message{{Role: "user", Content: "hi"}},
	}); err == nil || !strings.Contains(err.Error(), "no gemini connection") {
		t.Fatalf("Chat without a connection: err = %v", err)
	}
}

package cli

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/21xthSerenade/meguri/internal/provider"
)

func TestClientModels(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" {
			t.Errorf("unexpected path %s", r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"object":"list","data":[
			{"id":"openai/gpt-oss-120b","object":"model","owned_by":"groq"},
			{"id":"openai/gpt-oss-20b","object":"model","owned_by":"groq"},
			{"id":"gemini-3.8-flash","object":"model","owned_by":"gemini"}]}`)
	}))
	defer srv.Close()

	c := NewClient(srv.URL)
	models, err := c.Models(context.Background())
	if err != nil {
		t.Fatalf("Models: %v", err)
	}
	if len(models) != 3 {
		t.Fatalf("got %d models, want 3", len(models))
	}
	if models[0] != (Model{ID: "openai/gpt-oss-120b", Provider: "groq"}) {
		t.Errorf("models[0] = %+v", models[0])
	}
	if models[2].Provider != "gemini" {
		t.Errorf("models[2] = %+v", models[2])
	}
}

func TestClientAlive(t *testing.T) {
	ok := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		fmt.Fprint(w, `{"object":"list","data":[]}`)
	}))
	defer ok.Close()
	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer bad.Close()

	c := NewClient(ok.URL)
	if !c.Alive(context.Background()) {
		t.Error("Alive on a healthy server = false")
	}
	c = NewClient(bad.URL)
	if c.Alive(context.Background()) {
		t.Error("Alive on a 500 server = true")
	}
	c = NewClient("http://127.0.0.1:1") // nothing listens here
	if c.Alive(context.Background()) {
		t.Error("Alive on an unreachable server = true")
	}
}

func TestClientChatStream(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/chat/completions" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		flusher := w.(http.Flusher)
		fmt.Fprint(w, "data: {\"id\":\"1\",\"object\":\"chat.completion.chunk\",\"created\":1,\"model\":\"openai/gpt-oss-120b\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"Hel\"},\"finish_reason\":null}]}\n\n")
		flusher.Flush()
		fmt.Fprint(w, "data: {\"id\":\"1\",\"object\":\"chat.completion.chunk\",\"created\":1,\"model\":\"openai/gpt-oss-120b\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"lo!\"},\"finish_reason\":null}]}\n\n")
		flusher.Flush()
		fmt.Fprint(w, "data: {\"id\":\"1\",\"object\":\"chat.completion.chunk\",\"created\":1,\"model\":\"openai/gpt-oss-120b\",\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":10,\"completion_tokens\":5,\"total_tokens\":15}}\n\n")
		flusher.Flush()
		fmt.Fprint(w, "data: [DONE]\n\n")
		flusher.Flush()
	}))
	defer srv.Close()

	c := NewClient(srv.URL)
	var got strings.Builder
	usage, model, finished, err := c.ChatStream(context.Background(), "auto",
		[]provider.Message{{Role: "user", Content: "Hello"}},
		func(s string) { got.WriteString(s) })
	if err != nil {
		t.Fatalf("ChatStream: %v", err)
	}
	if !finished {
		t.Error("finished = false, want true")
	}
	if got.String() != "Hello!" {
		t.Errorf("content = %q, want %q", got.String(), "Hello!")
	}
	if model != "openai/gpt-oss-120b" {
		t.Errorf("model = %q", model)
	}
	if usage.TotalTokens != 15 || usage.PromptTokens != 10 || usage.CompletionTokens != 5 {
		t.Errorf("usage = %+v", usage)
	}
}

func TestClientChatStreamUpstreamError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
		fmt.Fprint(w, `{"error":{"message":"all providers failed","type":"meguri_error","code":"upstream_error"}}`)
	}))
	defer srv.Close()

	c := NewClient(srv.URL)
	_, _, _, err := c.ChatStream(context.Background(), "auto",
		[]provider.Message{{Role: "user", Content: "hi"}}, nil)
	if err == nil {
		t.Fatal("expected an error, got nil")
	}
	if !strings.Contains(err.Error(), "all providers failed") {
		t.Errorf("error = %v, want the server message", err)
	}
}

func TestClientChatStreamInterrupted(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		flusher := w.(http.Flusher)
		// One content chunk, then the connection just ends: no stop
		// chunk, no [DONE].
		fmt.Fprint(w, "data: {\"model\":\"m\",\"choices\":[{\"delta\":{\"content\":\"part\"},\"finish_reason\":null}]}\n\n")
		flusher.Flush()
	}))
	defer srv.Close()

	c := NewClient(srv.URL)
	var got strings.Builder
	_, _, finished, err := c.ChatStream(context.Background(), "auto",
		[]provider.Message{{Role: "user", Content: "hi"}},
		func(s string) { got.WriteString(s) })
	if finished {
		t.Error("finished = true, want false for a cut-off stream")
	}
	if err == nil {
		t.Error("expected ErrStreamInterrupted, got nil")
	}
	if got.String() != "part" {
		t.Errorf("content = %q, want %q", got.String(), "part")
	}
}

func TestClientUsageToday(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("range") != "today" {
			t.Errorf("range = %q", r.URL.Query().Get("range"))
		}
		fmt.Fprint(w, `{"groq":{"requests":3,"errors":0,"tokens":150,"prompt_tokens":90,"completion_tokens":60}}`)
	}))
	defer srv.Close()

	c := NewClient(srv.URL)
	u, err := c.UsageToday(context.Background())
	if err != nil {
		t.Fatalf("UsageToday: %v", err)
	}
	if u["groq"].Tokens != 150 || u["groq"].PromptTokens != 90 {
		t.Errorf("usage = %+v", u["groq"])
	}
}

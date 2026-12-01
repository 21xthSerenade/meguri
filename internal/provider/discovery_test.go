package provider

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const listModelsJSON = `{"object":"list","data":[
	{"id":"gpt-oss-120b","object":"model"},
	{"id":"openai/gpt-oss-120b","object":"model"},
	{"id":"whisper-large-v3","object":"model"},
	{"id":"gpt-4o-mini-tts","object":"model"},
	{"id":"text-embedding-3-small","object":"model"},
	{"id":"gemini-3.1-flash-image","object":"model"},
	{"id":"openai/gpt-oss-safeguard-20b","object":"model"},
	{"id":"gemini-3.8-live","object":"model"},
	{"id":"brand-new-chat-model","object":"model"}
]}`

func TestFetchModelListFiltersNonChat(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/models" {
			t.Errorf("path = %q, want /models", r.URL.Path)
		}
		if got := r.Header.Get("Authorization"); got != "Bearer sk-test" {
			t.Errorf("Authorization = %q", got)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(listModelsJSON))
	}))
	defer srv.Close()

	got, err := fetchModelList(context.Background(), srv.Client(), srv.URL+"/models", map[string]string{"Authorization": "Bearer sk-test"})
	if err != nil {
		t.Fatalf("fetchModelList: %v", err)
	}
	want := []string{"gpt-oss-120b", "openai/gpt-oss-120b", "openai/gpt-oss-safeguard-20b", "brand-new-chat-model"}
	if len(got) != len(want) {
		t.Fatalf("models = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("models[%d] = %q, want %q", i, got[i], want[i])
		}
	}
}

func TestFetchModelListErrors(t *testing.T) {
	unauth := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":"bad key"}`))
	}))
	defer unauth.Close()
	if _, err := fetchModelList(context.Background(), unauth.Client(), unauth.URL+"/models", nil); StatusCodeOf(err) != 401 {
		t.Fatalf("unauthorized: err = %v", err)
	}

	badJSON := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`not json`))
	}))
	defer badJSON.Close()
	if _, err := fetchModelList(context.Background(), badJSON.Client(), badJSON.URL+"/models", nil); err == nil {
		t.Fatal("bad JSON: expected error")
	}

	empty := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"data":[{"id":"whisper-large-v3"}]}`))
	}))
	defer empty.Close()
	if _, err := fetchModelList(context.Background(), empty.Client(), empty.URL+"/models", nil); err == nil {
		t.Fatal("all-filtered list: expected error")
	}
}

func TestDiscoverModelsOpenAICompatible(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/models" {
			t.Errorf("path = %q, want /models", r.URL.Path)
		}
		_, _ = w.Write([]byte(listModelsJSON))
	}))
	defer srv.Close()

	p := NewOpenAI("mock", srv.URL, []string{"sk-test"}, []string{"old-model"})
	got, err := p.DiscoverModels(context.Background())
	if err != nil {
		t.Fatalf("DiscoverModels: %v", err)
	}
	if len(got) != 4 || got[0] != "gpt-oss-120b" {
		t.Fatalf("discovered = %v", got)
	}
	// Discovery does not change the list by itself; SetModels does.
	if ms := p.Models(); len(ms) != 1 || ms[0] != "old-model" {
		t.Fatalf("Models before SetModels = %v", ms)
	}
	p.SetModels(got)
	if ms := p.Models(); len(ms) != 4 || ms[3] != "brand-new-chat-model" {
		t.Fatalf("Models after SetModels = %v", ms)
	}
}

func TestDiscoverModelsAnthropic(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" {
			t.Errorf("path = %q, want /v1/models", r.URL.Path)
		}
		if got := r.Header.Get("x-api-key"); got != "sk-ant-test" {
			t.Errorf("x-api-key = %q", got)
		}
		if got := r.Header.Get("anthropic-version"); got != anthropicVersion {
			t.Errorf("anthropic-version = %q", got)
		}
		_, _ = w.Write([]byte(`{"data":[
			{"id":"claude-opus-5-5","type":"model"},
			{"id":"claude-sonnet-5-5","type":"model"}
		]}`))
	}))
	defer srv.Close()

	p := NewAnthropic("mock", srv.URL, []string{"sk-ant-test"}, nil)
	got, err := p.DiscoverModels(context.Background())
	if err != nil {
		t.Fatalf("DiscoverModels: %v", err)
	}
	if len(got) != 2 || got[0] != "claude-opus-5-5" || got[1] != "claude-sonnet-5-5" {
		t.Fatalf("discovered = %v", got)
	}
	p.SetModels(got)
	if ms := p.Models(); len(ms) != 2 || !strings.Contains(strings.Join(ms, ","), "claude-opus-5-5") {
		t.Fatalf("Models after SetModels = %v", ms)
	}
}

// TestLastDiscoveryError covers v0.2.1: a failed discovery (e.g. a
// rejected key, 401) is remembered so the dashboard can say so, and a
// later success clears it.
func TestLastDiscoveryError(t *testing.T) {
	fail := true
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if fail {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":"bad key"}`))
			return
		}
		_, _ = w.Write([]byte(listModelsJSON))
	}))
	defer srv.Close()

	p := NewOpenAI("mock", srv.URL, []string{"sk-bad"}, nil)
	if err := p.LastDiscoveryError(); err != nil {
		t.Fatalf("before any fetch: err = %v", err)
	}
	if _, err := p.DiscoverModels(context.Background()); StatusCodeOf(err) != 401 {
		t.Fatalf("discovery failure: err = %v", err)
	}
	if err := p.LastDiscoveryError(); err == nil || StatusCodeOf(err) != 401 {
		t.Fatalf("LastDiscoveryError = %v, want a 401", err)
	}
	fail = false
	if _, err := p.DiscoverModels(context.Background()); err != nil {
		t.Fatalf("discovery success: %v", err)
	}
	if err := p.LastDiscoveryError(); err != nil {
		t.Fatalf("after success: err = %v, want nil", err)
	}
}

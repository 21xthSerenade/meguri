package gemini

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/21xthSerenade/meguri/internal/providers"
	"github.com/21xthSerenade/meguri/internal/providers/openaicompat"
)

func TestMetadata(t *testing.T) {
	if Metadata.ID != "gemini" || Metadata.Name != "Gemini" {
		t.Fatalf("metadata = %s/%s, want gemini/Gemini", Metadata.ID, Metadata.Name)
	}
	if Metadata.PricingURL == "" && "gemini" != "muse" {
		t.Fatalf("provider ID has no official pricing URL declared")
	}
	if len(StaticModels) == 0 {
		t.Fatal("static fallback model list is empty")
	}
	for _, m := range StaticModels {
		if m.ID == "" {
			t.Fatal("static model with empty ID")
		}
		if len(m.Capabilities) == 0 {
			t.Fatalf("static model %s has no capabilities", m.ID)
		}
	}
}

func TestNewWithoutKeyReportsNoKeyYet(t *testing.T) {
	p := New(providers.Config{})
	if p.Health() != providers.HealthNoKeyYet {
		t.Fatalf("health = %s, want No key yet", p.Health())
	}
	if got := p.ModelIDs(); len(got) == 0 {
		t.Fatal("ModelIDs empty with static list")
	}
}

func TestRegistryBuildsProvider(t *testing.T) {
	p, err := providers.DefaultRegistry().Build("gemini", providers.Config{APIKey: "k"})
	if err != nil {
		t.Fatalf("registry Build ID: %v", err)
	}
	if p.ID() != "gemini" {
		t.Fatalf("built id = %s, want gemini", p.ID())
	}
}

func TestChatUsesDefaultModelAndParsesUsage(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"model":"gemini-2.5-flash","choices":[{"message":{"content":"ok"}}],"usage":{"prompt_tokens":10,"completion_tokens":5,"total_tokens":15}}`))
	}))
	defer srv.Close()
	client := openaicompat.New(openaicompat.Config{
		Name: "gemini", BaseURL: srv.URL, Keys: []string{"k"}, Models: StaticModels,
	})
	client.SetHTTP(srv.Client())
	p := &Provider{providers.NewBase(Metadata, StaticModels, client)}
	// No model named: Provider.Chat must fill in the default.
	resp, err := p.Chat(context.Background(), providers.ChatRequest{
		Messages: []providers.Message{{Role: "user", Content: "hi"}},
	})
	if err != nil {
		t.Fatalf("Chat: %v", err)
	}
	if resp.Content != "ok" || resp.Usage.TotalTokens != 15 {
		t.Fatalf("resp = %+v, want ok/15", resp)
	}
	if resp.Provider != "gemini" {
		t.Fatalf("resp.Provider = %s, want gemini", resp.Provider)
	}
}

func TestTestConnection401(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		w.Write([]byte(`bad key`))
	}))
	defer srv.Close()
	client := openaicompat.New(openaicompat.Config{
		Name: "gemini", BaseURL: srv.URL, Keys: []string{"bad"}, Models: StaticModels,
	})
	client.SetHTTP(srv.Client())
	p := &Provider{providers.NewBase(Metadata, StaticModels, client)}
	if err := p.Test(context.Background()); err == nil {
		t.Fatal("Test with 401 succeeded, want error")
	}
	if p.Health() != providers.HealthKeyRejected {
		t.Fatalf("health = %s, want Key rejected", p.Health())
	}
}

func TestPricingSourceDeclared(t *testing.T) {
	src := PricingSource()
	if src.ProviderID() != "gemini" {
		t.Fatalf("pricing source provider = %s, want gemini", src.ProviderID())
	}
	if src.URL() != PricingURL {
		t.Fatalf("pricing source URL = %s, want %s", src.URL(), PricingURL)
	}
}

func TestQuotaSource(t *testing.T) {
	if HasQuotaEndpoint() && QuotaEndpoint == "" {
		t.Fatal("HasQuotaEndpoint true with empty endpoint")
	}
}

func TestChatUsesOAuthTokenFn(t *testing.T) {
	var gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"model":"gemini-2.5-flash","choices":[{"message":{"content":"ok"}}],"usage":{"prompt_tokens":10,"completion_tokens":5,"total_tokens":15}}`))
	}))
	defer srv.Close()
	// An OAuth account is built with TokenFn and no API key: the
	// client must send the fresh OAuth token as Bearer, or every
	// chat fails with "no API key configured".
	p := New(providers.Config{BaseURL: srv.URL, TokenFn: func(ctx context.Context) (string, error) { return "oauth-tok-1", nil }})
	resp, err := p.Chat(context.Background(), providers.ChatRequest{
		Messages: []providers.Message{{Role: "user", Content: "hi"}},
	})
	if err != nil {
		t.Fatalf("Chat: %v", err)
	}
	if resp.Content != "ok" {
		t.Fatalf("resp = %+v, want ok", resp)
	}
	if gotAuth != "Bearer oauth-tok-1" {
		t.Fatalf("Authorization = %q, want Bearer oauth-tok-1 (the OAuth token was ignored)", gotAuth)
	}
}

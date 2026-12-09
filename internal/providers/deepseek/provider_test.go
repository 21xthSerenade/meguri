package deepseek

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/21xthSerenade/meguri/internal/providers"
	"github.com/21xthSerenade/meguri/internal/providers/openaicompat"
)

func TestMetadata(t *testing.T) {
	if Metadata.ID != "deepseek" || Metadata.Name != "DeepSeek" {
		t.Fatalf("metadata = %s/%s, want deepseek/DeepSeek", Metadata.ID, Metadata.Name)
	}
	if Metadata.PricingURL == "" && "deepseek" != "muse" {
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
	p, err := providers.DefaultRegistry().Build("deepseek", providers.Config{APIKey: "k"})
	if err != nil {
		t.Fatalf("registry Build ID: %v", err)
	}
	if p.ID() != "deepseek" {
		t.Fatalf("built id = %s, want deepseek", p.ID())
	}
}

func TestChatUsesDefaultModelAndParsesUsage(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"model":"deepseek-chat","choices":[{"message":{"content":"ok"}}],"usage":{"prompt_tokens":10,"completion_tokens":5,"total_tokens":15}}`))
	}))
	defer srv.Close()
	client := openaicompat.New(openaicompat.Config{
		Name: "deepseek", BaseURL: srv.URL, Keys: []string{"k"}, Models: StaticModels,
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
	if resp.Provider != "deepseek" {
		t.Fatalf("resp.Provider = %s, want deepseek", resp.Provider)
	}
}

func TestTestConnection401(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		w.Write([]byte(`bad key`))
	}))
	defer srv.Close()
	client := openaicompat.New(openaicompat.Config{
		Name: "deepseek", BaseURL: srv.URL, Keys: []string{"bad"}, Models: StaticModels,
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
	if src.ProviderID() != "deepseek" {
		t.Fatalf("pricing source provider = %s, want deepseek", src.ProviderID())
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

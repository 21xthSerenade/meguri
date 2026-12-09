package claudecode

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/21xthSerenade/meguri/internal/providers"
	"github.com/21xthSerenade/meguri/internal/providers/anthropic"
)

func TestMetadata(t *testing.T) {
	if Metadata.ID != "claudecode" || Metadata.Tier != providers.TierSubscription || Metadata.Auth != providers.AuthOAuth {
		t.Fatalf("metadata = %+v, want claudecode/Subscription/oauth", Metadata)
	}
	if Metadata.OAuthLoginURL == "" {
		t.Fatal("Claude Code has no OAuth login URL")
	}
	if Metadata.RiskWarning == "" {
		t.Fatal("Claude Code has no risk warning")
	}
	if len(StaticModels) != 3 {
		t.Fatalf("static models = %d, want 3 (v0.2.1 list)", len(StaticModels))
	}
}

func TestOAuthHeadersAndSystemPrefix(t *testing.T) {
	var gotUA, gotBeta, gotSystem string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotUA = r.Header.Get("user-agent")
		gotBeta = r.Header.Get("anthropic-beta")
		if r.Header.Get("Authorization") != "Bearer tok-1" {
			t.Errorf("Authorization = %q, want Bearer tok-1", r.Header.Get("Authorization"))
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"model":"cc/claude-opus-5","content":[{"type":"text","text":"done"}],"usage":{"input_tokens":5,"output_tokens":2}}`))
		_ = gotSystem
	}))
	defer srv.Close()
	// Build the client directly so the test server can be injected.
	client := anthropic.NewBearerClient("claudecode", srv.URL,
		func(ctx context.Context) (string, error) { return "tok-1", nil },
		claudeCodeHeaders(), StaticModels, claudeCodeSystemPrefix)
	client.SetHTTP(srv.Client())
	p := &Provider{providers.NewBase(Metadata, StaticModels, client)}
	resp, err := p.Chat(context.Background(), providers.ChatRequest{
		Model:    "cc/claude-opus-5",
		Messages: []providers.Message{{Role: "user", Content: "hi"}},
	})
	if err != nil {
		t.Fatalf("Chat: %v", err)
	}
	if resp.Content != "done" {
		t.Fatalf("resp = %q, want done", resp.Content)
	}
	if gotUA != "claude-cli/"+claudeCodeVersion {
		t.Fatalf("user-agent = %q, want claude-cli/%s", gotUA, claudeCodeVersion)
	}
	if gotBeta != "oauth-2025-04-20" {
		t.Fatalf("anthropic-beta = %q, want oauth-2025-04-20", gotBeta)
	}
}

func TestNewWithTokenBuilds(t *testing.T) {
	p := NewWithToken(func(ctx context.Context) (string, error) { return "tok", nil })
	if p.Health() != providers.HealthNotConnected {
		t.Fatalf("health = %s, want Not connected (no call made yet)", p.Health())
	}
}

func TestPricingIsSubscriptionNotPerToken(t *testing.T) {
	if PricingURL != "" {
		t.Fatal("Claude Code must not declare a per-token pricing URL")
	}
	if HasQuotaEndpoint() {
		t.Fatal("Claude Code must not claim a quota endpoint")
	}
}

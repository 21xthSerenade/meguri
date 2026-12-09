package catalog_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/21xthSerenade/meguri/internal/providers"
	_ "github.com/21xthSerenade/meguri/internal/providers/anthropic"
	_ "github.com/21xthSerenade/meguri/internal/providers/antigravity"
	_ "github.com/21xthSerenade/meguri/internal/providers/catalog"
	_ "github.com/21xthSerenade/meguri/internal/providers/claudecode"
	_ "github.com/21xthSerenade/meguri/internal/providers/custom"
	_ "github.com/21xthSerenade/meguri/internal/providers/deepseek"
	_ "github.com/21xthSerenade/meguri/internal/providers/gemini"
	_ "github.com/21xthSerenade/meguri/internal/providers/groq"
	_ "github.com/21xthSerenade/meguri/internal/providers/mistral"
	_ "github.com/21xthSerenade/meguri/internal/providers/muse"
	_ "github.com/21xthSerenade/meguri/internal/providers/openai"
)

// mockupIDs are the 65 provider IDs in the Meguri Mobile Mockup
// (10 detailed + 55 MORE_PROVIDERS). The registry must contain all of
// them; "claude" is covered by the pre-existing claudecode provider
// (Claude Code OAuth), so it is checked separately.
var mockupIDs = []string{
	"gemini", "antigravity", "openai", "muse", "openrouter", "ollama",
	"groq", "qwen", "githubmodels",
	"deepseek", "mistral", "kimi", "cohere", "perplexity", "together",
	"fireworks", "cerebras", "sambanova", "grok", "metaai", "huggingface",
	"replicate", "azure", "bedrock", "vertex", "cloudflare", "nvidia",
	"blackbox", "kilo", "cursor", "windsurf", "codeium", "cody", "amazonq",
	"glm", "ernie", "dashscope", "doubao", "hunyuan", "minimax", "stepfun",
	"yi", "phi", "gemma", "llama", "falcon", "solar", "hyperbolic",
	"lepton", "novita", "deepinfra", "octoai", "ai21", "stability",
	"tabnine", "jetbrains", "mixtral", "commandr", "aya", "aleph",
	"anyscale", "runway", "elevenlabs", "midjourney",
}

// oauthIDs are the 19 mockup providers labelled "OAuth + API Key".
// In the registry they are the entries with an OAuthLoginURL set
// (claudecode carries the mockup's "Claude" OAuth).
var oauthIDs = []string{
	"gemini", "antigravity", "openai", "claudecode", "muse", "openrouter",
	"qwen", "githubmodels", "grok", "huggingface", "azure", "bedrock",
	"vertex", "kilo", "cursor", "windsurf", "codeium", "cody", "amazonq",
}

func TestRegistryHoldsAllMockupProviders(t *testing.T) {
	ids := providers.DefaultRegistry().IDs()
	have := make(map[string]bool, len(ids))
	for _, id := range ids {
		have[id] = true
	}
	for _, id := range mockupIDs {
		if !have[id] {
			t.Errorf("mockup provider %q missing from registry", id)
		}
	}
	if !have["claudecode"] {
		t.Error("claudecode (mockup \"Claude\") missing from registry")
	}
	// 65 mockup providers + anthropic (API-key Claude, a second auth
	// path the mockup folds into one tile) + custom (user-defined,
	// not part of the mockup's 65 count) = 67 registry IDs.
	if len(ids) != 67 {
		t.Fatalf("registry has %d providers, want 67: %v", len(ids), ids)
	}
}

func TestOAuthCountIs19(t *testing.T) {
	reg := providers.DefaultRegistry()
	var oauth []string
	for _, id := range reg.IDs() {
		p, err := reg.BuildFresh(id, providers.Config{})
		if err != nil {
			t.Fatalf("BuildFresh %s: %v", id, err)
		}
		if p.Metadata().OAuthLoginURL != "" {
			oauth = append(oauth, id)
		}
	}
	if len(oauth) != 19 {
		t.Fatalf("OAuth providers = %d, want 19: %v", len(oauth), oauth)
	}
	want := make(map[string]bool, len(oauthIDs))
	for _, id := range oauthIDs {
		want[id] = true
	}
	for _, id := range oauth {
		if !want[id] {
			t.Errorf("unexpected OAuth provider %q", id)
		}
	}
	for _, id := range oauthIDs {
		found := false
		for _, o := range oauth {
			if o == id {
				found = true
			}
		}
		if !found {
			t.Errorf("OAuth provider %q missing", id)
		}
	}
	// API-key-only mockup providers: 65 - 19 = 46.
	if got := 65 - len(oauth); got != 46 {
		t.Fatalf("API-key-only mockup providers = %d, want 46", got)
	}
}

func TestCatalogEntriesAreWellFormed(t *testing.T) {
	reg := providers.DefaultRegistry()
	seen := map[string]bool{}
	for _, id := range reg.IDs() {
		if seen[id] {
			t.Fatalf("duplicate provider id %q", id)
		}
		seen[id] = true
		p, err := reg.BuildFresh(id, providers.Config{})
		if err != nil {
			t.Fatalf("BuildFresh %s: %v", id, err)
		}
		m := p.Metadata()
		if m.Name == "" {
			t.Errorf("%s: empty name", id)
		}
		switch m.Tier {
		case providers.TierFree, providers.TierCheap, providers.TierSubscription, providers.TierPaid:
		default:
			t.Errorf("%s: bad tier %q", id, m.Tier)
		}
		switch m.Auth {
		case providers.AuthAPIKey, providers.AuthOAuth, providers.AuthLocal, providers.AuthCookie, providers.AuthNone:
		default:
			t.Errorf("%s: bad auth %q", id, m.Auth)
		}
		if m.OAuthLoginURL != "" && !strings.HasPrefix(m.OAuthLoginURL, "https://") {
			t.Errorf("%s: OAuth login URL %q is not https", id, m.OAuthLoginURL)
		}
		if m.PricingURL != "" && !strings.HasPrefix(m.PricingURL, "https://") {
			t.Errorf("%s: pricing URL %q is not https", id, m.PricingURL)
		}
		// Unofficial OAuth must carry a risk warning.
		if m.OAuthLoginURL != "" && strings.Contains(m.Description, "unofficial") && m.RiskWarning == "" {
			t.Errorf("%s: unofficial OAuth without a risk warning", id)
		}
		for _, model := range p.Models() {
			if strings.TrimSpace(model.ID) == "" {
				t.Errorf("%s: static model with empty id", id)
			}
		}
	}
}

// fakeUpstream is an OpenAI-compatible server answering /models and
// /chat/completions with canned data.
func fakeUpstream(t *testing.T) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/models":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": []map[string]any{{"id": "fake-smoke-1"}, {"id": "fake-smoke-2"}},
			})
		case "/chat/completions":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"choices": []map[string]any{{"message": map[string]any{"content": "smoke ok"}}},
				"model":   "fake-smoke-1",
				"usage":   map[string]any{"prompt_tokens": 3, "completion_tokens": 2, "total_tokens": 5},
			})
		default:
			http.NotFound(w, r)
		}
	}))
}

func TestLiveCatalogProviderAgainstFakeUpstream(t *testing.T) {
	srv := fakeUpstream(t)
	defer srv.Close()
	ctx := context.Background()
	reg := providers.DefaultRegistry()

	// A live entry (openrouter) pointed at the fake upstream: chat and
	// model discovery both work through the shared client.
	p, err := reg.BuildFresh("openrouter", providers.Config{APIKey: "sk-test", BaseURL: srv.URL})
	if err != nil {
		t.Fatalf("BuildFresh openrouter: %v", err)
	}
	if p.Health() != providers.HealthNotConnected {
		t.Fatalf("health before any call = %s, want Not connected", p.Health())
	}
	models, err := p.DiscoverModels(ctx)
	if err != nil {
		t.Fatalf("DiscoverModels: %v", err)
	}
	if len(models) != 2 || models[0].ID != "fake-smoke-1" {
		t.Fatalf("DiscoverModels = %v, want [fake-smoke-1 fake-smoke-2]", models)
	}
	resp, err := p.Chat(ctx, providers.ChatRequest{Model: "fake-smoke-1", Messages: []providers.Message{{Role: "user", Content: "hi"}}})
	if err != nil {
		t.Fatalf("Chat: %v", err)
	}
	if resp.Content != "smoke ok" || resp.Usage.TotalTokens != 5 {
		t.Fatalf("Chat = %+v, want content smoke ok, 5 tokens", resp)
	}
	if p.Health() != providers.HealthReady {
		t.Fatalf("health after a good call = %s, want Ready", p.Health())
	}
	if err := p.Test(ctx); err != nil {
		t.Fatalf("Test: %v", err)
	}

	// A keyless live entry reports No key yet and refuses to chat.
	keyless, err := reg.BuildFresh("together", providers.Config{})
	if err != nil {
		t.Fatalf("BuildFresh together: %v", err)
	}
	if keyless.Health() != providers.HealthNoKeyYet {
		t.Fatalf("keyless health = %s, want No key yet", keyless.Health())
	}
}

func TestStubProvidersRefuseHonestly(t *testing.T) {
	ctx := context.Background()
	reg := providers.DefaultRegistry()
	stubs := []string{
		"azure", "bedrock", "vertex", "cursor", "windsurf", "codeium",
		"cody", "amazonq", "tabnine", "jetbrains", "metaai", "replicate",
		"stability", "runway", "elevenlabs", "midjourney", "phi", "gemma",
		"mixtral", "commandr", "aya", "falcon", "solar", "aleph", "yi",
		"cloudflare", "lepton",
	}
	for _, id := range stubs {
		p, err := reg.BuildFresh(id, providers.Config{APIKey: "sk-test"})
		if err != nil {
			t.Fatalf("BuildFresh %s: %v", id, err)
		}
		if _, err := p.Chat(ctx, providers.ChatRequest{Model: "x", Messages: []providers.Message{{Role: "user", Content: "hi"}}}); err == nil {
			t.Errorf("%s: Chat succeeded, want refusal", id)
		} else if strings.TrimSpace(err.Error()) == "" {
			t.Errorf("%s: refusal without a reason", id)
		}
		if _, err := p.DiscoverModels(ctx); err == nil {
			t.Errorf("%s: DiscoverModels succeeded, want refusal", id)
		}
		if err := p.Test(ctx); err == nil {
			t.Errorf("%s: Test succeeded, want refusal", id)
		}
	}
}

func TestDisabledProvidersStayDisabled(t *testing.T) {
	ctx := context.Background()
	reg := providers.DefaultRegistry()
	for _, id := range []string{"octoai", "anyscale"} {
		p, err := reg.BuildFresh(id, providers.Config{APIKey: "sk-test"})
		if err != nil {
			t.Fatalf("BuildFresh %s: %v", id, err)
		}
		if p.Health() != providers.HealthDisabled {
			t.Errorf("%s: health = %s, want Disabled", id, p.Health())
		}
		if p.Metadata().DisabledReason == "" {
			t.Errorf("%s: no disabled reason", id)
		}
		if _, err := p.Chat(ctx, providers.ChatRequest{}); err == nil {
			t.Errorf("%s: Chat succeeded, want refusal", id)
		}
	}
}

func TestOllamaNeedsNoKey(t *testing.T) {
	srv := fakeUpstream(t)
	defer srv.Close()
	ctx := context.Background()
	p, err := providers.DefaultRegistry().BuildFresh("ollama", providers.Config{BaseURL: srv.URL})
	if err != nil {
		t.Fatalf("BuildFresh ollama: %v", err)
	}
	if _, err := p.Chat(ctx, providers.ChatRequest{Model: "fake-smoke-1", Messages: []providers.Message{{Role: "user", Content: "hi"}}}); err != nil {
		t.Fatalf("keyless Ollama chat: %v", err)
	}
}

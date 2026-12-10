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
	"github.com/21xthSerenade/meguri/internal/providers/catalog"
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

// oauthIDs are the 7 providers with a REAL wired OAuth flow (B09).
// In the registry they are the entries with an OAuthLoginURL set
// (claudecode carries the mockup's "Claude" OAuth). Every other
// provider is API-key only: an OAuthLoginURL that only points at a
// login page made the UI show a Sign In button that could only fail
// with oauth_not_configured, so those URLs were removed (B09).
// OpenAI/Codex was NOT wired on purpose: the Codex public client
// only allow-lists localhost:1455/auth/callback and its tokens
// target chatgpt.com/backend-api/codex, not Meguri's callback or
// api.openai.com. Muse/Meta IS wired now (device flow + key mint,
// 2026-12-10) and OpenRouter IS wired (documented official PKCE).
var oauthIDs = []string{
	"gemini", "claudecode", "qwen", "githubmodels", "amazonq",
	"muse", "openrouter",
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

func TestOAuthCountIs7(t *testing.T) {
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
	if len(oauth) != 7 {
		t.Fatalf("OAuth providers = %d, want 7: %v", len(oauth), oauth)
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
	// API-key-only mockup providers: 65 - 7 = 58.
	if got := 65 - len(oauth); got != 58 {
		t.Fatalf("API-key-only mockup providers = %d, want 58", got)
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
	// No-API providers refuse with a named reason; cloudflare and
	// lepton are live OpenAI-compatible entries with no default URL,
	// so they refuse until a custom endpoint is set.
	stubs := []string{
		"cursor", "windsurf", "codeium",
		"cody", "amazonq", "tabnine", "jetbrains", "metaai", "aleph",
		"midjourney",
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

// TestNoStubKindRemains asserts the catalog has no unwired KindStub
// left: every entry is live (OpenAI / cloud / media), NoAPI, or
// Disabled — and the NoAPI set is exactly the 10 providers with no
// public API.
func TestNoStubKindRemains(t *testing.T) {
	var noAPI []string
	for _, e := range catalog.Entries {
		switch e.Kind {
		case catalog.KindOpenAI, catalog.KindAzure, catalog.KindBedrock,
			catalog.KindVertex, catalog.KindReplicate, catalog.KindMedia,
			catalog.KindDisabled:
			// Wired or honestly discontinued.
		case catalog.KindNoAPI:
			noAPI = append(noAPI, e.ID)
			if strings.TrimSpace(e.StubReason) == "" {
				t.Errorf("%s: NoAPI entry without a reason", e.ID)
			}
		default:
			t.Errorf("%s: unknown kind %v", e.ID, e.Kind)
		}
	}
	want := []string{"cursor", "windsurf", "codeium", "cody", "amazonq",
		"tabnine", "jetbrains", "metaai", "midjourney", "aleph"}
	if len(noAPI) != len(want) {
		t.Fatalf("NoAPI providers = %v, want %v", noAPI, want)
	}
	for i, id := range want {
		if noAPI[i] != id {
			t.Fatalf("NoAPI providers = %v, want %v", noAPI, want)
		}
	}
}

// TestMockupCountIs65 pins the dashboard count: 65 mockup providers,
// 67 registry IDs (anthropic + custom are extra, not mockup tiles).
func TestMockupCountIs65(t *testing.T) {
	ids := providers.DefaultRegistry().IDs()
	if len(ids) != 67 {
		t.Fatalf("registry has %d providers, want 67: %v", len(ids), ids)
	}
	mockup := catalog.MockupIDs(ids)
	if len(mockup) != catalog.MockupCount || len(mockup) != 65 {
		t.Fatalf("mockup providers = %d, want 65: %v", len(mockup), mockup)
	}
	if len(catalog.ExtraIDs) != 2 || catalog.ExtraIDs[0] != "anthropic" || catalog.ExtraIDs[1] != "custom" {
		t.Fatalf("ExtraIDs = %v, want [anthropic custom]", catalog.ExtraIDs)
	}
	for _, id := range mockup {
		if catalog.IsExtraID(id) {
			t.Errorf("mockup id %q is an extra id", id)
		}
	}
}

func TestDisabledProvidersStayDisabled(t *testing.T) {
	ctx := context.Background()
	reg := providers.DefaultRegistry()
	for _, id := range []string{"octoai", "anyscale", "yi"} {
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

// TestHFFamilyChatAgainstFakeUpstream proves the model families
// (phi, gemma, ...) really chat through the shared OpenAI-compatible
// client pointed at their Hugging Face router base URL: the catalog
// entry only changes the default BaseURL, so a fake upstream stands
// in for the router here.
func TestHFFamilyChatAgainstFakeUpstream(t *testing.T) {
	srv := fakeUpstream(t)
	defer srv.Close()
	ctx := context.Background()
	reg := providers.DefaultRegistry()
	for _, id := range []string{"phi", "gemma", "mixtral", "commandr", "aya", "falcon", "solar"} {
		p, err := reg.BuildFresh(id, providers.Config{APIKey: "hf-test", BaseURL: srv.URL})
		if err != nil {
			t.Fatalf("BuildFresh %s: %v", id, err)
		}
		resp, err := p.Chat(ctx, providers.ChatRequest{Model: "fake-smoke-1", Messages: []providers.Message{{Role: "user", Content: "hi"}}})
		if err != nil {
			t.Fatalf("%s Chat: %v", id, err)
		}
		if resp.Content != "smoke ok" {
			t.Fatalf("%s Chat = %q, want smoke ok", id, resp.Content)
		}
	}
}

// TestCloudProvidersBuild checks the four cloud backends build with
// honest health before any call: keyless is No key yet, keyed is Not
// connected, and a missing endpoint (azure/vertex) refuses with the
// setup hint instead of building a client that cannot work.
func TestCloudProvidersBuild(t *testing.T) {
	ctx := context.Background()
	reg := providers.DefaultRegistry()

	azureNoURL, err := reg.BuildFresh("azure", providers.Config{APIKey: "az-key"})
	if err != nil {
		t.Fatalf("BuildFresh azure: %v", err)
	}
	if _, err := azureNoURL.Chat(ctx, providers.ChatRequest{Model: "gpt-4o"}); err == nil || !strings.Contains(err.Error(), "deployment endpoint") {
		t.Fatalf("azure without endpoint: err = %v, want the deployment-endpoint hint", err)
	}

	vertexNoURL, err := reg.BuildFresh("vertex", providers.Config{APIKey: "k"})
	if err != nil {
		t.Fatalf("BuildFresh vertex: %v", err)
	}
	if _, err := vertexNoURL.Chat(ctx, providers.ChatRequest{Model: "gemini-2.5-flash"}); err == nil || !strings.Contains(err.Error(), "project/location endpoint") {
		t.Fatalf("vertex without endpoint: err = %v, want the project/location hint", err)
	}

	bedrockKeyless, err := reg.BuildFresh("bedrock", providers.Config{})
	if err != nil {
		t.Fatalf("BuildFresh bedrock: %v", err)
	}
	if bedrockKeyless.Health() != providers.HealthNoKeyYet {
		t.Fatalf("keyless bedrock health = %s, want No key yet", bedrockKeyless.Health())
	}

	replicateKeyed, err := reg.BuildFresh("replicate", providers.Config{APIKey: "r8-test"})
	if err != nil {
		t.Fatalf("BuildFresh replicate: %v", err)
	}
	if replicateKeyed.Health() != providers.HealthNotConnected {
		t.Fatalf("keyed replicate health = %s, want Not connected", replicateKeyed.Health())
	}
}

// TestMediaProvidersRefuseChat checks the media providers refuse chat
// with the media-only message (their real capability is the /v1
// image/audio/video endpoint, tested in their own packages).
func TestMediaProvidersRefuseChat(t *testing.T) {
	ctx := context.Background()
	reg := providers.DefaultRegistry()
	for id, want := range map[string]string{
		"stability":  "image generation only",
		"elevenlabs": "text-to-speech only",
		"runway":     "video generation only",
	} {
		p, err := reg.BuildFresh(id, providers.Config{APIKey: "sk-test"})
		if err != nil {
			t.Fatalf("BuildFresh %s: %v", id, err)
		}
		if _, err := p.Chat(ctx, providers.ChatRequest{Model: "x"}); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: Chat err = %v, want %q", id, err, want)
		}
	}
}

// TestPerplexitySearchBackend asserts the catalog wiring for
// /v1/search: a catalog-built Perplexity provider exposes a
// SearchBackend, and Antigravity (disabled, stub backend) does not.
func TestPerplexitySearchBackend(t *testing.T) {
	reg := providers.DefaultRegistry()

	// Any provider built on providers.Base exposes SearchBackend
	// through the embedded Base (Antigravity's Provider embeds it
	// too), so assert through the accessor, not a concrete type.
	type searchHolder interface {
		SearchBackend() (providers.SearchBackend, bool)
	}
	pplx, err := reg.BuildFresh("perplexity", providers.Config{APIKey: "pplx-test"})
	if err != nil {
		t.Fatalf("BuildFresh perplexity: %v", err)
	}
	holder, ok := pplx.(searchHolder)
	if !ok {
		t.Fatalf("perplexity provider %T has no SearchBackend accessor", pplx)
	}
	if _, ok := holder.SearchBackend(); !ok {
		t.Error("catalog-built Perplexity has no SearchBackend; /v1/search would 400")
	}

	ag, err := reg.BuildFresh("antigravity", providers.Config{APIKey: "k"})
	if err != nil {
		t.Fatalf("BuildFresh antigravity: %v", err)
	}
	agHolder, ok := ag.(searchHolder)
	if !ok {
		t.Fatalf("antigravity provider %T has no SearchBackend accessor", ag)
	}
	if _, ok := agHolder.SearchBackend(); ok {
		t.Error("Antigravity must not expose a SearchBackend (disabled provider)")
	}
}

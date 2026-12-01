package config

import (
	"os"
	"path/filepath"
	"testing"
)

const validYAML = `version: 1
listen: ":8080"
providers:
  - name: groq
    type: groq
    base_url: https://api.groq.com/openai/v1
    keys: [gsk-test]
    models: [openai/gpt-oss-120b]
router:
  order: [groq]
  aliases:
    auto: [groq]
`

func writeTemp(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "meguri.yaml")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestLoadValid(t *testing.T) {
	cfg, err := Load(writeTemp(t, validYAML))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Version != 1 || cfg.Listen != ":8080" {
		t.Fatalf("unexpected config: %+v", cfg)
	}
	if len(cfg.Providers) != 1 || cfg.Providers[0].Name != "groq" {
		t.Fatalf("unexpected providers: %+v", cfg.Providers)
	}
}

func TestLoadDefaultsListen(t *testing.T) {
	yaml := "version: 1\nproviders:\n  - name: groq\n    type: groq\n    keys: [k]\n    models: [m]\nrouter:\n  order: [groq]\n"
	cfg, err := Load(writeTemp(t, yaml))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Listen != ":8080" {
		t.Fatalf("want default listen :8080, got %q", cfg.Listen)
	}
}

func TestLoadRejects(t *testing.T) {
	cases := map[string]string{
		"bad version":  "version: 99\nproviders:\n  - name: a\n    type: groq\n    keys: [k]\n    models: [m]\n",
		"no providers": "version: 1\nproviders: []\n",
		"unknown type": "version: 1\nproviders:\n  - name: a\n    type: wat\n    keys: [k]\n    models: [m]\n",
		"dup name":     "version: 1\nproviders:\n  - name: a\n    type: groq\n    keys: [k]\n    models: [m]\n  - name: a\n    type: groq\n    keys: [k]\n    models: [m]\n",
		"bad order":    "version: 1\nproviders:\n  - name: a\n    type: groq\n    keys: [k]\n    models: [m]\nrouter:\n  order: [nope]\n",
		"bad alias":    "version: 1\nproviders:\n  - name: a\n    type: groq\n    keys: [k]\n    models: [m]\nrouter:\n  aliases:\n    auto: [nope]\n",
	}
	for name, yaml := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := Load(writeTemp(t, yaml)); err == nil {
				t.Fatalf("expected Load to fail")
			}
		})
	}
}

func TestLoadDiscover(t *testing.T) {
	// discover: true needs no static model list.
	discoverYAML := "version: 1\nproviders:\n  - name: groq\n    type: groq\n    keys: [k]\n    discover: true\nrouter:\n  order: [groq]\n"
	cfg, err := Load(writeTemp(t, discoverYAML))
	if err != nil {
		t.Fatalf("Load discover: %v", err)
	}
	if !cfg.Providers[0].Discover {
		t.Fatal("Discover not set")
	}
	if d, err := cfg.Providers[0].RefreshInterval(); err != nil || d != DefaultDiscoverRefresh {
		t.Fatalf("default refresh = %v, err = %v", d, err)
	}

	// Without discover, an empty model list is still an error.
	noModels := "version: 1\nproviders:\n  - name: groq\n    type: groq\n    keys: [k]\nrouter:\n  order: [groq]\n"
	if _, err := Load(writeTemp(t, noModels)); err == nil {
		t.Fatal("expected Load to fail without models or discover")
	}

	// discover_refresh "0" disables periodic refresh; "30s" is too short.
	for _, refresh := range []string{"0", "30m", "12h"} {
		yaml := "version: 1\nproviders:\n  - name: groq\n    type: groq\n    keys: [k]\n    discover: true\n    discover_refresh: \"" + refresh + "\"\nrouter:\n  order: [groq]\n"
		if _, err := Load(writeTemp(t, yaml)); err != nil {
			t.Fatalf("Load discover_refresh %q: %v", refresh, err)
		}
	}
	for _, refresh := range []string{"soon", "30s", "-1h"} {
		yaml := "version: 1\nproviders:\n  - name: groq\n    type: groq\n    keys: [k]\n    discover: true\n    discover_refresh: \"" + refresh + "\"\nrouter:\n  order: [groq]\n"
		if _, err := Load(writeTemp(t, yaml)); err == nil {
			t.Fatalf("expected Load to fail for discover_refresh %q", refresh)
		}
	}
}

func TestLoadMissingFile(t *testing.T) {
	if _, err := Load(filepath.Join(t.TempDir(), "nope.yaml")); err == nil {
		t.Fatalf("expected Load to fail on missing file")
	}
}

// TestLoadKeylessProvider covers v0.2.1: a provider with no keys is
// valid (dormant until a key is added or an OAuth connection is made),
// a blank key string is still rejected, and an OAuth provider needs
// neither keys nor a static model list.
func TestLoadKeylessProvider(t *testing.T) {
	keyless := "version: 1\nproviders:\n  - name: a\n    type: groq\n    keys: []\n    models: [m]\nrouter:\n  order: [a]\n"
	if _, err := Load(writeTemp(t, keyless)); err != nil {
		t.Fatalf("Load keyless provider: %v", err)
	}
	// A keyless provider needs no models and no discover either: it is
	// dormant, so there is nothing to serve yet.
	keylessBare := "version: 1\nproviders:\n  - name: a\n    type: groq\n    keys: []\nrouter:\n  order: [a]\n"
	if _, err := Load(writeTemp(t, keylessBare)); err != nil {
		t.Fatalf("Load keyless provider with no models: %v", err)
	}
	// But a provider WITH keys and no models (and no discover) is still
	// a config mistake.
	keyedNoModels := "version: 1\nproviders:\n  - name: a\n    type: groq\n    keys: [gsk-x]\nrouter:\n  order: [a]\n"
	if _, err := Load(writeTemp(t, keyedNoModels)); err == nil {
		t.Fatal("expected Load to fail on a keyed provider with no models")
	}
	blank := "version: 1\nproviders:\n  - name: a\n    type: groq\n    keys: [\"  \"]\n    models: [m]\nrouter:\n  order: [a]\n"
	if _, err := Load(writeTemp(t, blank)); err == nil {
		t.Fatal("expected Load to fail on a blank key")
	}
	oauth := "version: 1\nproviders:\n  - name: cc\n    type: claude-code\n    kind: oauth\n    keys: []\nrouter:\n  order: [cc]\n"
	cfg, err := Load(writeTemp(t, oauth))
	if err != nil {
		t.Fatalf("Load oauth provider: %v", err)
	}
	if cfg.Providers[0].Kind != KindOAuth {
		t.Fatalf("kind = %q, want oauth", cfg.Providers[0].Kind)
	}
	oauthID := "version: 1\nproviders:\n  - name: g\n    type: gemini\n    keys: []\n    discover: true\n    oauth_client_id: 1234567890-abc.apps.googleusercontent.com\nrouter:\n  order: [g]\n"
	cfg, err = Load(writeTemp(t, oauthID))
	if err != nil {
		t.Fatalf("Load oauth_client_id: %v", err)
	}
	if cfg.Providers[0].OAuthClientID != "1234567890-abc.apps.googleusercontent.com" {
		t.Fatalf("oauth_client_id = %q", cfg.Providers[0].OAuthClientID)
	}
}

func TestTokenPoolsValid(t *testing.T) {
	yaml := validYAML + `
token_pools:
  - name: gemini-hydrogen
    limit: 1000000
    models: [gemini-4-hydrogen]
  - name: gemini-flash-lite
    limit: 500000
    models: [gemini-3.8-flash, gemini-3.5-flash-lite]
`
	cfg, err := Load(writeTemp(t, yaml))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(cfg.TokenPools) != 2 {
		t.Fatalf("pools = %d, want 2", len(cfg.TokenPools))
	}
	if p := cfg.PoolForModel("gemini-3.5-flash-lite"); p == nil || p.Name != "gemini-flash-lite" || p.Limit != 500000 {
		t.Fatalf("PoolForModel(gemini-3.5-flash-lite) = %+v", p)
	}
	if p := cfg.PoolForModel("openai/gpt-oss-120b"); p != nil {
		t.Fatalf("PoolForModel(unpooled) = %+v, want nil", p)
	}
}

func TestTokenPoolsRejects(t *testing.T) {
	cases := map[string]string{
		"duplicate pool name": "token_pools:\n  - {name: p, limit: 10, models: [a]}\n  - {name: p, limit: 10, models: [b]}\n",
		"zero limit":          "token_pools:\n  - {name: p, limit: 0, models: [a]}\n",
		"negative limit":      "token_pools:\n  - {name: p, limit: -5, models: [a]}\n",
		"no models":           "token_pools:\n  - {name: p, limit: 10, models: []}\n",
		"model in two pools":  "token_pools:\n  - {name: p1, limit: 10, models: [a]}\n  - {name: p2, limit: 10, models: [a, b]}\n",
		"empty pool name":     "token_pools:\n  - {name: '', limit: 10, models: [a]}\n",
	}
	for name, pools := range cases {
		if _, err := Load(writeTemp(t, validYAML+"\n"+pools)); err == nil {
			t.Fatalf("expected Load to fail for %s", name)
		}
	}
}

// TestLoadExampleConfig guards the shipped example: it must always load
// and its token pools must parse.
func TestLoadExampleConfig(t *testing.T) {
	cfg, err := Load("../../configs/meguri.example.yaml")
	if err != nil {
		t.Fatalf("Load example config: %v", err)
	}
	if len(cfg.TokenPools) != 2 {
		t.Fatalf("example token_pools = %d, want 2", len(cfg.TokenPools))
	}
	if p := cfg.PoolForModel("gemini-3.8-flash"); p == nil || p.Name != "gemini-flash-lite" {
		t.Fatalf("PoolForModel(gemini-3.8-flash) = %+v", p)
	}
}

// TestLoadKindAndPrices covers the v4 config additions: provider kind
// defaults to "api-key", and the optional per-model price table.
func TestLoadKindAndPrices(t *testing.T) {
	yaml := validYAML + `
prices:
  openai/gpt-oss-120b:
    input: 0.15
    output: 0.60
`
	cfg, err := Load(writeTemp(t, yaml))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	// No kind in the YAML: defaults to api-key.
	if cfg.Providers[0].Kind != KindAPIKey {
		t.Fatalf("kind = %q, want %q (default)", cfg.Providers[0].Kind, KindAPIKey)
	}
	p, ok := cfg.PriceForModel("openai/gpt-oss-120b")
	if !ok || p.Input != 0.15 || p.Output != 0.60 {
		t.Fatalf("PriceForModel = %+v, %v", p, ok)
	}
	if _, ok := cfg.PriceForModel("no-such-model"); ok {
		t.Fatalf("PriceForModel for an unpriced model must report false")
	}

	// Explicit kind is kept.
	yaml2 := `version: 1
listen: ":8080"
providers:
  - name: groq
    type: groq
    kind: free-tier
    keys: [gsk-test]
    models: [openai/gpt-oss-120b]
router:
  order: [groq]
`
	cfg2, err := Load(writeTemp(t, yaml2))
	if err != nil {
		t.Fatalf("Load explicit kind: %v", err)
	}
	if cfg2.Providers[0].Kind != KindFreeTier {
		t.Fatalf("kind = %q, want %q", cfg2.Providers[0].Kind, KindFreeTier)
	}
}

func TestLoadKindAndPricesRejects(t *testing.T) {
	cases := map[string]string{
		"unknown kind": `version: 1
providers:
  - name: a
    type: groq
    kind: magic
    keys: [k]
    models: [m]
`,
		"negative input price":  validYAML + "\nprices:\n  m:\n    input: -1\n    output: 0\n",
		"negative output price": validYAML + "\nprices:\n  m:\n    input: 0\n    output: -0.5\n",
	}
	for name, content := range cases {
		if _, err := Load(writeTemp(t, content)); err == nil {
			t.Fatalf("expected Load to fail for %s", name)
		}
	}
}

package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/21xthSerenade/meguri/internal/config"
	"github.com/21xthSerenade/meguri/internal/oauth"
	"github.com/21xthSerenade/meguri/internal/provider"
)

func writeConfig(t *testing.T, yaml string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "meguri.yaml")
	if err := os.WriteFile(path, []byte(yaml), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func providerNames(providers []provider.Provider) []string {
	out := make([]string, 0, len(providers))
	for _, p := range providers {
		out = append(out, p.Name())
	}
	return out
}

func TestBuildProvidersDormant(t *testing.T) {
	yaml := `version: 1
providers:
  - name: groq
    type: groq
    base_url: https://api.groq.com/openai/v1
    keys: []
    models: []
    discover: true
  - name: openai
    type: openai
    base_url: https://api.openai.com/v1
    keys: [sk-test]
    models: [gpt-5]
  - name: claude-code
    type: claude-code
    kind: oauth
    base_url: https://api.anthropic.com
  - name: gemini
    type: gemini
    base_url: https://generativelanguage.googleapis.com/v1beta/openai/
    keys: []
    discover: true
router:
  order: [groq, openai, claude-code, gemini]
`
	cfg, err := config.Load(writeConfig(t, yaml))
	if err != nil {
		t.Fatal(err)
	}
	store, err := oauth.New(filepath.Join(t.TempDir(), "oauth.json"))
	if err != nil {
		t.Fatal(err)
	}
	providers, err := buildProviders(cfg, store)
	if err != nil {
		t.Fatal(err)
	}
	// Only openai has a key; groq (keyless), claude-code (no
	// connection) and gemini (no key, no connection) are dormant and
	// must never be constructed.
	if got := providerNames(providers); len(got) != 1 || got[0] != "openai" {
		t.Fatalf("built = %v, want only openai", got)
	}
}

func TestBuildProvidersOAuth(t *testing.T) {
	yaml := `version: 1
providers:
  - name: claude-code
    type: claude-code
    kind: oauth
    base_url: https://api.anthropic.com
  - name: gemini
    type: gemini
    base_url: https://generativelanguage.googleapis.com/v1beta/openai/
    keys: [AIza-test]
    models: [gemini-2.5-flash]
    discover: true
router:
  order: [claude-code, gemini]
`
	cfg, err := config.Load(writeConfig(t, yaml))
	if err != nil {
		t.Fatal(err)
	}
	store, err := oauth.New(filepath.Join(t.TempDir(), "oauth.json"))
	if err != nil {
		t.Fatal(err)
	}
	// A claude-code connection makes the provider appear, with its
	// static cc/ models; gemini with a key AND a connection is built
	// in OAuth mode (keys + token cycled).
	if err := store.Add(oauth.Connection{
		Provider: "claude-code", Account: "Claude.ai account",
		AccessToken: "tok", RefreshToken: "ref",
		ExpiresAt: time.Now().Add(time.Hour),
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.Add(oauth.Connection{
		Provider: "gemini", Account: "tester@gmail.com",
		AccessToken: "tok", RefreshToken: "ref",
		ExpiresAt: time.Now().Add(time.Hour),
	}); err != nil {
		t.Fatal(err)
	}
	providers, err := buildProviders(cfg, store)
	if err != nil {
		t.Fatal(err)
	}
	if got := providerNames(providers); len(got) != 2 {
		t.Fatalf("built = %v, want claude-code + gemini", got)
	}
	for _, p := range providers {
		if p.Name() == "claude-code" {
			if ms := p.Models(); len(ms) != 3 || ms[0] != "cc/claude-opus-5-5" {
				t.Fatalf("claude-code models = %v", ms)
			}
		}
	}
	// Disconnect claude-code: it goes dormant again.
	if _, err := store.Remove("claude-code", "Claude.ai account"); err != nil {
		t.Fatal(err)
	}
	providers, err = buildProviders(cfg, store)
	if err != nil {
		t.Fatal(err)
	}
	if got := providerNames(providers); len(got) != 1 || got[0] != "gemini" {
		t.Fatalf("after disconnect built = %v, want only gemini", got)
	}
}

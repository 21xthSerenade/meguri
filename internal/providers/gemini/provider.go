// Package gemini is the Gemini provider (OpenAI-compatible wire format).
package gemini

import (
	"strings"

	"github.com/21xthSerenade/meguri/internal/providers"
	"github.com/21xthSerenade/meguri/internal/providers/openaicompat"
)

// DefaultBaseURL is the provider's API root.
const DefaultBaseURL = "https://generativelanguage.googleapis.com/v1beta/openai"

// DefaultModel is the model used when a chat request names none.
const DefaultModel = "gemini-2.5-flash"

// Metadata is the static registration data for Gemini.
var Metadata = providers.Metadata{
	ID:            "gemini",
	Name:          "Gemini",
	Tier:          providers.TierFree,
	Auth:          providers.AuthAPIKey,
	Capabilities:  []providers.Capability{providers.CapChat},
	Description:   "Google Gemini API over its OpenAI-compatible endpoint. The Gemini CLI Google login is an unofficial OAuth lane for routers.",
	PricingURL:    "https://ai.google.dev/gemini-api/docs/pricing",
	OAuthLoginURL: "https://accounts.google.com",
	RiskWarning:   "Unofficial OAuth via Gemini CLI: the CLI login is not a public OAuth API for routers; use your own Google account.",
}

// Provider is the Gemini provider: a providers.Base over the shared
// OpenAI-compatible client.
type Provider struct {
	*providers.Base
}

// New builds the Gemini provider. An empty API key is legal: the
// provider reports HealthNoKeyYet until an account is connected.
func New(cfg providers.Config) *Provider {
	baseURL := strings.TrimSpace(cfg.BaseURL)
	if baseURL == "" {
		baseURL = DefaultBaseURL
	}
	var keys []string
	if strings.TrimSpace(cfg.APIKey) != "" {
		keys = []string{cfg.APIKey}
	}
	client := newClient(baseURL, keys, cfg)
	return &Provider{providers.NewBase(Metadata, StaticModels, client)}
}

func init() {
	providers.RegisterBuiltin("gemini", func(cfg providers.Config) (providers.Provider, error) {
		return New(cfg), nil
	})
}

// Compile-time check: openaicompat.Client implements the backend.
var _ providers.ChatBackend = (*openaicompat.Client)(nil)

// Package openai is the OpenAI provider (OpenAI-compatible wire format).
package openai

import (
	"strings"

	"github.com/21xthSerenade/meguri/internal/providers"
	"github.com/21xthSerenade/meguri/internal/providers/openaicompat"
)

// DefaultBaseURL is the provider's API root.
const DefaultBaseURL = "https://api.openai.com/v1"

// DefaultModel is the model used when a chat request names none.
const DefaultModel = "gpt-5"

// Metadata is the static registration data for OpenAI.
var Metadata = providers.Metadata{
	ID:           "openai",
	Name:         "OpenAI",
	Tier:         providers.TierPaid,
	Auth:         providers.AuthAPIKey,
	Capabilities: []providers.Capability{providers.CapChat},
	Description:  "OpenAI API: GPT models over the OpenAI chat-completions API. API key only (B09): the ChatGPT/Codex OAuth lane is NOT wired — the Codex public client only allow-lists localhost:1455/auth/callback and its tokens target chatgpt.com/backend-api/codex, not Meguri's callback or api.openai.com — so no Sign In button is shown.",
	PricingURL:   "https://openai.com/api/pricing/",
}

// Provider is the OpenAI provider: a providers.Base over the shared
// OpenAI-compatible client.
type Provider struct {
	*providers.Base
}

// New builds the OpenAI provider. An empty API key is legal: the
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
	providers.RegisterBuiltin("openai", func(cfg providers.Config) (providers.Provider, error) {
		return New(cfg), nil
	})
}

// Compile-time check: openaicompat.Client implements the backend.
var _ providers.ChatBackend = (*openaicompat.Client)(nil)

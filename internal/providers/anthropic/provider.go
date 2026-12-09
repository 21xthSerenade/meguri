// Package anthropic is the Anthropic API provider.
//
// Anthropic has no OpenAI-compatible endpoint, so this package owns the
// whole Messages API translation (system prompt as a top-level field,
// content blocks, SSE event types). The same client serves Claude Code
// OAuth (see claudecode): bearer token + Claude Code headers instead of
// an API key.
package anthropic

import (
	"strings"

	"github.com/21xthSerenade/meguri/internal/providers"
)

// DefaultBaseURL is the Anthropic API root.
const DefaultBaseURL = "https://api.anthropic.com"

// DefaultModel is the model used when a chat request names none.
const DefaultModel = "claude-sonnet-4-5"

// Metadata is the static registration data for Anthropic.
var Metadata = providers.Metadata{
	ID:           "anthropic",
	Name:         "Anthropic",
	Tier:         providers.TierPaid,
	Auth:         providers.AuthAPIKey,
	Capabilities: []providers.Capability{providers.CapChat},
	Description:  "Anthropic API: Claude models over the Messages API.",
	PricingURL:   "https://www.anthropic.com/pricing",
}

// Provider is the Anthropic provider: a providers.Base over the
// Anthropic Messages API client.
type Provider struct {
	*providers.Base
}

// New builds the Anthropic provider. An empty API key is legal: the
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
	providers.RegisterBuiltin("anthropic", func(cfg providers.Config) (providers.Provider, error) {
		return New(cfg), nil
	})
}

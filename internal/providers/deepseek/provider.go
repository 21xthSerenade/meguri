// Package deepseek is the DeepSeek provider (OpenAI-compatible wire format).
package deepseek

import (
	"strings"

	"github.com/21xthSerenade/meguri/internal/providers"
	"github.com/21xthSerenade/meguri/internal/providers/openaicompat"
)

// DefaultBaseURL is the provider's API root.
const DefaultBaseURL = "https://api.deepseek.com/v1"

// DefaultModel is the model used when a chat request names none.
const DefaultModel = "deepseek-chat"

// Metadata is the static registration data for DeepSeek.
var Metadata = providers.Metadata{
	ID:           "deepseek",
	Name:         "DeepSeek",
	Tier:         providers.TierCheap,
	Auth:         providers.AuthAPIKey,
	Capabilities: []providers.Capability{providers.CapChat},
	Description:  "DeepSeek API: chat and reasoning models.",
	PricingURL:   "https://api-docs.deepseek.com/quick_start/pricing",
}

// Provider is the DeepSeek provider: a providers.Base over the shared
// OpenAI-compatible client.
type Provider struct {
	*providers.Base
}

// New builds the DeepSeek provider. An empty API key is legal: the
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
	providers.RegisterBuiltin("deepseek", func(cfg providers.Config) (providers.Provider, error) {
		return New(cfg), nil
	})
}

// Compile-time check: openaicompat.Client implements the backend.
var _ providers.ChatBackend = (*openaicompat.Client)(nil)

// Package custom is the user-defined provider: any OpenAI-compatible
// endpoint the user adds themselves (Ollama local, LM Studio, their
// own server) via endpoint + API key in Settings > Providers > Add
// Custom Provider. Meguri auto-detects its models from the endpoint.
package custom

import (
	"strings"

	"github.com/21xthSerenade/meguri/internal/providers"
)

// DefaultModel is empty: a custom provider has no known default until
// its models are detected.
const DefaultModel = ""

// Metadata is the static registration data for custom providers.
var Metadata = providers.Metadata{
	ID:           "custom",
	Name:         "Custom Provider",
	Tier:         providers.TierFree,
	Auth:         providers.AuthAPIKey,
	Capabilities: []providers.Capability{providers.CapChat},
	Description:  "User-defined OpenAI-compatible endpoint (Ollama, LM Studio, own server). Models are auto-detected.",
}

// Provider is a custom provider: a providers.Base over the shared
// OpenAI-compatible client pointed at the user's endpoint.
type Provider struct {
	*providers.Base
}

// New builds a custom provider. cfg.BaseURL is REQUIRED (the user's
// endpoint); without it the provider cannot work and reports
// HealthNotConnected.
func New(cfg providers.Config) *Provider {
	baseURL := strings.TrimSuffix(strings.TrimSpace(cfg.BaseURL), "/")
	var keys []string
	if strings.TrimSpace(cfg.APIKey) != "" {
		keys = []string{cfg.APIKey}
	}
	client := newClient(baseURL, keys, cfg)
	return &Provider{providers.NewBase(Metadata, StaticModels, client)}
}

func init() {
	providers.RegisterBuiltin("custom", func(cfg providers.Config) (providers.Provider, error) {
		return New(cfg), nil
	})
}

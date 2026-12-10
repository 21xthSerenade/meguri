// Package muse is the Muse AI provider (OpenAI-compatible wire format).
package muse

import (
	"strings"

	"github.com/21xthSerenade/meguri/internal/providers"
	"github.com/21xthSerenade/meguri/internal/providers/openaicompat"
)

// DefaultBaseURL is the provider's API root.
const DefaultBaseURL = "https://api.meta.ai/v1"

// DefaultModel is the model used when a chat request names none.
const DefaultModel = "muse-spark-1.3"

// Metadata is the static registration data for Muse AI.
var Metadata = providers.Metadata{
	ID:            "muse",
	Name:          "Muse AI",
	Tier:          providers.TierPaid,
	Auth:          providers.AuthAPIKey,
	Capabilities:  []providers.Capability{providers.CapChat},
	Description:   "Muse AI (Meta Model API): Muse Spark and Muse Wonder models. Two ways to connect: an API key (MODEL_API_KEY), or a Meta Account login (device code at auth.meta.com, which mints a ~24h chat key).",
	PricingURL:    "",
	OAuthLoginURL: "https://auth.meta.com",
	RiskWarning:   "Unofficial OAuth via Meta device login: Meta publishes no public OAuth flow for third-party routers, so this login can stop working at any time; the minted chat key lasts about 24 hours and is re-minted while your Meta sign-in lasts. Use a spare Meta account, not your main one.",
}

// Provider is the Muse AI provider: a providers.Base over the shared
// OpenAI-compatible client.
type Provider struct {
	*providers.Base
}

// New builds the Muse AI provider. An empty API key is legal: the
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
	providers.RegisterBuiltin("muse", func(cfg providers.Config) (providers.Provider, error) {
		return New(cfg), nil
	})
}

// Compile-time check: openaicompat.Client implements the backend.
var _ providers.ChatBackend = (*openaicompat.Client)(nil)

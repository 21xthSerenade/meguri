// Package antigravity lists Google's Antigravity AI IDE as a provider,
// DISABLED by default with a risk warning. It is shown in Settings >
// Providers (not hidden), but no working proxy path is built for it in
// this slice: the route is unofficial, proxying it violates Google's
// ToS, and Google accounts have been reported banned or shadow-banned
// for it. Deprecated/hidden in 9Router's UI for the same reason.
package antigravity

import (
	"errors"

	"github.com/21xthSerenade/meguri/internal/providers"
)

// RiskWarning is the notice shown on the Antigravity detail page.
const RiskWarning = "Deprecated in 9Router. Unofficial: proxying Antigravity violates Google ToS and Google accounts have been reported banned/shadow-banned. Use at your own risk. OFF / not recommended by default."

// Metadata is the static registration data for Antigravity.
var Metadata = providers.Metadata{
	ID:             "antigravity",
	Name:           "Antigravity",
	Tier:           providers.TierSubscription,
	Auth:           providers.AuthOAuth,
	Capabilities:   []providers.Capability{providers.CapChat, providers.CapImage, providers.CapSearch},
	Description:    "Google Antigravity AI IDE (Cloud Code Assist API). Shown for completeness; disabled by default.",
	OAuthLoginURL:  "https://antigravity.google/",
	Disabled:       true,
	DisabledReason: "unofficial proxying violates Google ToS; accounts have been reported banned/shadow-banned",
	RiskWarning:    RiskWarning,
}

// ErrDisabled is returned by every Antigravity operation.
var ErrDisabled = errors.New("provider antigravity is disabled: unofficial proxying violates Google ToS; accounts have been reported banned/shadow-banned")

// Provider is the Antigravity provider: a providers.Base over a stub
// backend that always refuses. There is deliberately no working proxy
// path in this slice.
type Provider struct {
	*providers.Base
}

// New builds the (disabled) Antigravity provider.
func New(cfg providers.Config) *Provider {
	return &Provider{providers.NewBase(Metadata, StaticModels, newStubBackend())}
}

func init() {
	providers.RegisterBuiltin("antigravity", func(cfg providers.Config) (providers.Provider, error) {
		return New(cfg), nil
	})
}

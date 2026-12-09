// Package claudecode is the Claude Code OAuth provider (v0.2.1 flow,
// re-registered for v0.3.0): the same Anthropic subscription models,
// reached through a claude.ai login instead of an API key.
//
// The provider speaks Anthropic's Messages API exactly like the
// API-key provider, but authenticates with a fresh OAuth access token
// (Authorization: Bearer) and sends the headers the Claude Code CLI
// sends, so Anthropic sees a Claude Code client:
//
//   - anthropic-beta: oauth-2025-04-20 — required for OAuth tokens.
//   - User-Agent: claude-cli/<version>, X-App: cli, plus the
//     X-Stainless-* runtime headers.
//   - The system prompt starts with Claude Code's identity line: OAuth
//     requests are gated to the Claude Code product, which expects it.
//
// The model list is static: the OAuth surface has no /models endpoint.
// The provider is only built while at least one connection exists.
package claudecode

import (
	"context"
	"runtime"
	"strings"

	"github.com/21xthSerenade/meguri/internal/providers"
	"github.com/21xthSerenade/meguri/internal/providers/anthropic"
)

// DefaultBaseURL is the Anthropic API root.
const DefaultBaseURL = "https://api.anthropic.com"

// DefaultModel is the model used when a chat request names none.
const DefaultModel = "cc/claude-opus-5"

// ClaudeCodeModels is the static model list for the OAuth surface.
var ClaudeCodeModels = []string{
	"cc/claude-opus-5-5",
	"cc/claude-opus-5",
	"cc/claude-fable-5-2",
}

// claudeCodeVersion is the Claude Code release the headers present as.
const claudeCodeVersion = "2.1.322"

// claudeCodeSystemPrefix is the identity line OAuth requests carry at
// the start of the system prompt.
const claudeCodeSystemPrefix = "You are Claude Code, Anthropic's official CLI for Claude."

// Metadata is the static registration data for Claude Code.
var Metadata = providers.Metadata{
	ID:            "claudecode",
	Name:          "Claude Code",
	Tier:          providers.TierSubscription,
	Auth:          providers.AuthOAuth,
	Capabilities:  []providers.Capability{providers.CapChat},
	Description:   "Claude Code subscription via claude.ai login (OAuth, auto token refresh).",
	OAuthLoginURL: "https://claude.ai/login",
	RiskWarning:   "Subscription OAuth: requests run against your Claude Pro/Max plan. Unofficial proxying of a subscription can violate Anthropic's terms; use your own account.",
}

// Provider is the Claude Code provider.
type Provider struct {
	*providers.Base
}

// New builds the Claude Code provider. token supplies a fresh access
// token per request (refreshing behind the scenes); token must not be
// nil — the provider is only built while a connection exists.
func New(cfg providers.Config) *Provider {
	baseURL := strings.TrimSpace(cfg.BaseURL)
	if baseURL == "" {
		baseURL = DefaultBaseURL
	}
	client := anthropic.NewBearerClient("claudecode", baseURL, cfg.TokenFn, claudeCodeHeaders(), StaticModels, claudeCodeSystemPrefix)
	return &Provider{providers.NewBase(Metadata, StaticModels, client)}
}

// NewWithToken builds the Claude Code provider from an explicit token
// function (used by the OAuth flow in internal/oauth).
func NewWithToken(token func(ctx context.Context) (string, error)) *Provider {
	return New(providers.Config{TokenFn: token})
}

// claudeCodeHeaders are the extra headers every Claude Code request
// carries. Arch/OS follow the machine Meguri runs on.
func claudeCodeHeaders() map[string]string {
	arch := runtime.GOARCH
	osName := "Linux"
	switch runtime.GOOS {
	case "darwin":
		osName = "MacOS"
	case "windows":
		osName = "Windows"
	}
	return map[string]string{
		"anthropic-beta": "oauth-2025-04-20",
		"anthropic-dangerous-direct-browser-access": "true",
		"user-agent":                  "claude-cli/" + claudeCodeVersion,
		"x-app":                       "cli",
		"x-stainless-lang":            "js",
		"x-stainless-package-version": "0.80.0",
		"x-stainless-runtime":         "node",
		"x-stainless-runtime-version": "v24.14.0",
		"x-stainless-arch":            arch,
		"x-stainless-os":              osName,
		"x-stainless-timeout":         "600",
	}
}

func init() {
	providers.RegisterBuiltin("claudecode", func(cfg providers.Config) (providers.Provider, error) {
		return New(cfg), nil
	})
}

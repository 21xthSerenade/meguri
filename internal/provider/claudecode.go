package provider

import (
	"context"
	"runtime"
)

// Claude Code OAuth (v0.2.1): the same Anthropic subscription models,
// reached through a claude.ai login instead of an API key.
//
// The provider speaks Anthropic's Messages API exactly like the
// API-key provider, but authenticates with a fresh OAuth access token
// (Authorization: Bearer) and sends the headers the Claude Code CLI
// sends, so Anthropic sees a Claude Code client:
//
//   - anthropic-beta: oauth-2025-04-20 — required for OAuth tokens;
//     without it Anthropic rejects the Bearer token. (The v0.2.1 spec's
//     draft value claude-code-20250514 was checked at build time and is
//     not the OAuth beta.)
//   - User-Agent: claude-cli/<version>, X-App: cli, plus the
//     X-Stainless-* runtime headers captured from Claude Code.
//   - The system prompt starts with Claude Code's identity line: OAuth
//     requests are gated to the Claude Code product, which expects it.
//
// The model list is static: the OAuth surface has no /models endpoint.
// Models only appear while a connection exists — the server does not
// build this provider at all until the first login.

// ClaudeCodeModels is the static model list for the OAuth surface.
var ClaudeCodeModels = []string{
	"cc/claude-opus-5-5",
	"cc/claude-opus-5",
	"cc/claude-fable-5-2",
}

// claudeCodeVersion is the Claude Code release the headers present as.
// It must stay at or above the oldest release Anthropic accepts.
const claudeCodeVersion = "2.1.322"

// claudeCodeSystemPrefix is the identity line OAuth requests carry at
// the start of the system prompt.
const claudeCodeSystemPrefix = "You are Claude Code, Anthropic's official CLI for Claude."

// claudeCodeHeaders are the extra headers every Claude Code request
// carries, on top of Authorization + anthropic-version. Arch/OS follow
// the machine Meguri runs on; the rest is Claude Code's fingerprint.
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

// NewClaudeCode builds the Claude Code OAuth provider. token supplies a
// fresh access token per request (refreshing behind the scenes); the
// provider is only built while at least one connection exists, so
// token must not be nil. disabled lists models the user turned off.
func NewClaudeCode(name, baseURL string, token func(context.Context) (string, error), disabled []string) *anthropicProvider {
	p := newAnthropicWithBearer(name, baseURL, ClaudeCodeModels, token, claudeCodeHeaders())
	p.SetDisabled(disabled)
	return p
}

package antigravity

import "github.com/21xthSerenade/meguri/internal/providers"

// StaticModels lists the Antigravity models known from 9Router, for
// display only. They are never used while the provider is disabled.
var StaticModels = []providers.ModelInfo{
	{ID: "antigravity-gemini-3-pro", DisplayName: "Antigravity Gemini 3 Pro", ContextTokens: 1048576, Capabilities: []providers.Capability{providers.CapChat}},
	{ID: "antigravity-gemini-3-flash", DisplayName: "Antigravity Gemini 3 Flash", ContextTokens: 1048576, Capabilities: []providers.Capability{providers.CapChat}},
	{ID: "antigravity-claude-opus-4-5-thinking", DisplayName: "Antigravity Claude Opus 4.5 Thinking", ContextTokens: 200000, Capabilities: []providers.Capability{providers.CapChat}},
	{ID: "antigravity-claude-sonnet-4-5-thinking", DisplayName: "Antigravity Claude Sonnet 4.5 Thinking", ContextTokens: 200000, Capabilities: []providers.Capability{providers.CapChat}},
}

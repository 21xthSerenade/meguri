package anthropic

import "github.com/21xthSerenade/meguri/internal/providers"

// StaticModels is the fallback model list, used only when the live
// fetch (GET /v1/models) fails. The live sync refreshes this list.
var StaticModels = []providers.ModelInfo{
	{ID: "claude-opus-4-5", DisplayName: "Claude Opus 4.5", ContextTokens: 200000, Capabilities: []providers.Capability{providers.CapChat}},
	{ID: "claude-sonnet-4-5", DisplayName: "Claude Sonnet 4.5", ContextTokens: 200000, Capabilities: []providers.Capability{providers.CapChat}},
	{ID: "claude-haiku-4-5", DisplayName: "Claude Haiku 4.5", ContextTokens: 200000, Capabilities: []providers.Capability{providers.CapChat}},
}

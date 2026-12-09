package openai

import "github.com/21xthSerenade/meguri/internal/providers"

// StaticModels is the fallback model list, used only when the live
// fetch (GET /v1/models) fails. Context sizes are the provider's
// published windows; the live sync refreshes this list.
var StaticModels = []providers.ModelInfo{
	{ID: "gpt-5", DisplayName: "GPT-5", ContextTokens: 400000, Capabilities: []providers.Capability{providers.CapChat}},
	{ID: "gpt-5-mini", DisplayName: "GPT-5 mini", ContextTokens: 400000, Capabilities: []providers.Capability{providers.CapChat}},
	{ID: "gpt-4.1", DisplayName: "GPT-4.1", ContextTokens: 1047576, Capabilities: []providers.Capability{providers.CapChat}},
	{ID: "gpt-4o", DisplayName: "GPT-4o", ContextTokens: 128000, Capabilities: []providers.Capability{providers.CapChat}},
	{ID: "gpt-4o-mini", DisplayName: "GPT-4o mini", ContextTokens: 128000, Capabilities: []providers.Capability{providers.CapChat}},
}

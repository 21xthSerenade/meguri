package deepseek

import "github.com/21xthSerenade/meguri/internal/providers"

// StaticModels is the fallback model list, used only when the live
// fetch (GET /v1/models) fails. The live sync refreshes this list.
var StaticModels = []providers.ModelInfo{
	{ID: "deepseek-chat", DisplayName: "DeepSeek Chat", ContextTokens: 64000, Capabilities: []providers.Capability{providers.CapChat}},
	{ID: "deepseek-reasoner", DisplayName: "DeepSeek Reasoner", ContextTokens: 64000, Capabilities: []providers.Capability{providers.CapChat}},
}

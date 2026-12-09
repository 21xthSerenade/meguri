package mistral

import "github.com/21xthSerenade/meguri/internal/providers"

// StaticModels is the fallback model list, used only when the live
// fetch (GET /v1/models) fails. The live sync refreshes this list.
var StaticModels = []providers.ModelInfo{
	{ID: "mistral-large-latest", DisplayName: "Mistral Large", ContextTokens: 131072, Capabilities: []providers.Capability{providers.CapChat}},
	{ID: "mistral-small-latest", DisplayName: "Mistral Small", ContextTokens: 131072, Capabilities: []providers.Capability{providers.CapChat}},
	{ID: "codestral-latest", DisplayName: "Codestral", ContextTokens: 256000, Capabilities: []providers.Capability{providers.CapChat}},
}

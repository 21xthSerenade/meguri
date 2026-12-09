package gemini

import "github.com/21xthSerenade/meguri/internal/providers"

// StaticModels is the fallback model list, used only when the live
// fetch (GET /v1/models) fails. The live sync refreshes this list.
var StaticModels = []providers.ModelInfo{
	{ID: "gemini-2.5-pro", DisplayName: "Gemini 2.5 Pro", ContextTokens: 1048576, Capabilities: []providers.Capability{providers.CapChat}},
	{ID: "gemini-2.5-flash", DisplayName: "Gemini 2.5 Flash", ContextTokens: 1048576, Capabilities: []providers.Capability{providers.CapChat}},
	{ID: "gemini-2.5-flash-lite", DisplayName: "Gemini 2.5 Flash-Lite", ContextTokens: 1048576, Capabilities: []providers.Capability{providers.CapChat}},
	{ID: "gemini-2.0-flash", DisplayName: "Gemini 2.0 Flash", ContextTokens: 1048576, Capabilities: []providers.Capability{providers.CapChat}},
}

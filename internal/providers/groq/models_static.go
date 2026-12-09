package groq

import "github.com/21xthSerenade/meguri/internal/providers"

// StaticModels is the fallback model list, used only when the live
// fetch (GET /v1/models) fails. The live sync refreshes this list.
var StaticModels = []providers.ModelInfo{
	{ID: "llama-3.3-70b-versatile", DisplayName: "Llama 3.3 70B Versatile", ContextTokens: 131072, Capabilities: []providers.Capability{providers.CapChat}},
	{ID: "openai/gpt-oss-120b", DisplayName: "GPT-OSS 120B", ContextTokens: 131072, Capabilities: []providers.Capability{providers.CapChat}},
	{ID: "openai/gpt-oss-20b", DisplayName: "GPT-OSS 20B", ContextTokens: 131072, Capabilities: []providers.Capability{providers.CapChat}},
	{ID: "qwen/qwen3-32b", DisplayName: "Qwen3 32B", ContextTokens: 131072, Capabilities: []providers.Capability{providers.CapChat}},
	{ID: "meta-llama/llama-4-scout-17b-16e-instruct", DisplayName: "Llama 4 Scout", ContextTokens: 131072, Capabilities: []providers.Capability{providers.CapChat}},
}

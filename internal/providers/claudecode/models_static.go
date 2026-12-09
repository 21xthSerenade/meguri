package claudecode

import "github.com/21xthSerenade/meguri/internal/providers"

// StaticModels is the model list for the Claude Code OAuth surface.
// It is static by design: the OAuth surface has no /models endpoint.
// Models only appear while a connection exists.
var StaticModels = []providers.ModelInfo{
	{ID: "cc/claude-opus-5-5", DisplayName: "Claude Opus 5.5 (Claude Code)", ContextTokens: 200000, Capabilities: []providers.Capability{providers.CapChat}},
	{ID: "cc/claude-opus-5", DisplayName: "Claude Opus 5 (Claude Code)", ContextTokens: 200000, Capabilities: []providers.Capability{providers.CapChat}},
	{ID: "cc/claude-fable-5-2", DisplayName: "Claude Fable 5.2 (Claude Code)", ContextTokens: 200000, Capabilities: []providers.Capability{providers.CapChat}},
}

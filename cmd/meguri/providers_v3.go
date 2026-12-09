package main

// Blank imports register every built-in provider into the default
// registry (each provider's init() calls providers.RegisterBuiltin).
// Without this file, serve3 would see an empty registry.
import (
	_ "github.com/21xthSerenade/meguri/internal/providers/anthropic"
	_ "github.com/21xthSerenade/meguri/internal/providers/antigravity"
	_ "github.com/21xthSerenade/meguri/internal/providers/catalog"
	_ "github.com/21xthSerenade/meguri/internal/providers/claudecode"
	_ "github.com/21xthSerenade/meguri/internal/providers/custom"
	_ "github.com/21xthSerenade/meguri/internal/providers/deepseek"
	_ "github.com/21xthSerenade/meguri/internal/providers/gemini"
	_ "github.com/21xthSerenade/meguri/internal/providers/groq"
	_ "github.com/21xthSerenade/meguri/internal/providers/mistral"
	_ "github.com/21xthSerenade/meguri/internal/providers/muse"
	_ "github.com/21xthSerenade/meguri/internal/providers/openai"
)

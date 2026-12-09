package claudecode

import (
	"context"

	"github.com/21xthSerenade/meguri/internal/providers"
	"github.com/21xthSerenade/meguri/internal/providers/anthropic"
)

// newClient builds the Anthropic bearer client for Claude Code. It is
// kept as a separate constructor so the OAuth flow can build the
// client without going through the registry.
func newClient(token func(ctx context.Context) (string, error)) *anthropic.Client {
	return anthropic.NewBearerClient("claudecode", DefaultBaseURL, token, claudeCodeHeaders(), StaticModels, claudeCodeSystemPrefix)
}

// Compile-time check: the bearer client implements the backend.
var _ providers.ChatBackend = (*anthropic.Client)(nil)

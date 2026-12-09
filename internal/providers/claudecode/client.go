package claudecode

import (
	"github.com/21xthSerenade/meguri/internal/providers"
	"github.com/21xthSerenade/meguri/internal/providers/anthropic"
)

// Compile-time check: the bearer client implements the backend.
var _ providers.ChatBackend = (*anthropic.Client)(nil)

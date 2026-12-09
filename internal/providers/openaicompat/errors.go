// Package openaicompat is the shared OpenAI-compatible client reused by
// most providers: chat completions, GET /v1/models, and error mapping.
// Providers that speak another wire format (Anthropic) do not use it.
package openaicompat

import (
	"github.com/21xthSerenade/meguri/internal/providers"
)

// IsRetryable reports whether err is a retryable upstream failure.
func IsRetryable(err error) bool { return providers.IsRetryable(err) }

// StatusCodeOf extracts the HTTP status code from err, or 0.
func StatusCodeOf(err error) int { return providers.StatusCodeOf(err) }

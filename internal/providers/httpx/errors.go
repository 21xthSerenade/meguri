// Package httpx is the shared HTTP layer for v0.3.0 providers: one
// client (timeout, limited retry, custom headers), one SSE reader, and
// one error mapping so every provider classifies failures the same way.
package httpx

import (
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/21xthSerenade/meguri/internal/providers"
)

// MapError converts an HTTP response (or transport failure) into a
// providers.StatusError. Non-2xx bodies are truncated to 4 KiB.
func MapError(resp *http.Response, err error) error {
	if err != nil {
		return &providers.StatusError{StatusCode: 0, Body: err.Error()}
	}
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return nil
	}
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	return &providers.StatusError{
		StatusCode: resp.StatusCode,
		Body:       strings.TrimSpace(string(raw)),
	}
}

// IsRetryableStatus reports whether an HTTP status is worth retrying on
// another provider/key: 401/403 (bad key here, next provider differs),
// 429, 5xx. Other 4xx fail fast.
func IsRetryableStatus(code int) bool {
	return code == http.StatusUnauthorized ||
		code == http.StatusForbidden ||
		code == http.StatusTooManyRequests ||
		(code >= 500 && code <= 599)
}

// Errorf builds a wrapped error with context, for non-HTTP failures.
func Errorf(format string, args ...any) error {
	return fmt.Errorf(format, args...)
}

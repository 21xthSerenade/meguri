package gemini

import (
	"github.com/21xthSerenade/meguri/internal/providers"
	"github.com/21xthSerenade/meguri/internal/providers/openaicompat"
)

// newClient builds the shared OpenAI-compatible client for Gemini.
// KeyFn carries the OAuth token: a Google login stores the access
// token as the OAuth credential, and the client must read it fresh
// per request (with auto-refresh behind it) instead of the key
// ring. Without this, an OAuth account built with no API key
// failed every chat with "no API key configured".
func newClient(baseURL string, keys []string, cfg providers.Config) *openaicompat.Client {
	return openaicompat.New(openaicompat.Config{
		Name:    "gemini",
		BaseURL: baseURL,
		Keys:    keys,
		KeyFn:   cfg.TokenFn,
		Models:  StaticModels,
		Headers: cfg.Headers,
	})
}

package muse

import (
	"github.com/21xthSerenade/meguri/internal/providers"
	"github.com/21xthSerenade/meguri/internal/providers/openaicompat"
)

// newClient builds the shared OpenAI-compatible client for Muse AI.
// KeyFn carries the OAuth token: a Meta Account login stores the
// minted LLM|... key as the OAuth access token, and the client must
// read it fresh per request (with refresh-mint behind it) instead
// of the key ring. Without this, an OAuth account built with no API
// key and failed every chat with "no API key configured".
func newClient(baseURL string, keys []string, cfg providers.Config) *openaicompat.Client {
	return openaicompat.New(openaicompat.Config{
		Name:    "muse",
		BaseURL: baseURL,
		Keys:    keys,
		KeyFn:   cfg.TokenFn,
		Models:  StaticModels,
		Headers: cfg.Headers,
	})
}

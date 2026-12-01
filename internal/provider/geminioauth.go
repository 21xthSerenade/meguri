package provider

import (
	"context"
	"sync/atomic"
)

// Gemini OAuth (v0.2.1): the same Gemini provider as the API-key one,
// authenticated with a Google login instead of (or in addition to) keys.
//
// The OAuth token is a plain Bearer token on the existing Gemini
// endpoint (the Developer API surface — §6c of the v0.2.1 spec), so
// discovery works exactly as it does for keys: GET {baseURL}/models
// with the token. The only difference is the credential source.
//
// TokenSource supplies a fresh OAuth access token for a provider. It
// is an interface so this package never depends on the oauth store.
type TokenSource interface {
	AccessToken(ctx context.Context, provider string) (string, error)
}

// GeminiOAuthKeyFunc returns a credential function that cycles the
// static API keys first and then the fresh OAuth token, in that order.
// With no static keys it always returns the OAuth token; with no
// connection it returns the store's "connect your account" error.
func GeminiOAuthKeyFunc(src TokenSource, keys []string) func(context.Context) (string, error) {
	var n atomic.Uint64
	return func(ctx context.Context) (string, error) {
		total := uint64(len(keys) + 1)
		slot := (n.Add(1) - 1) % total
		if int(slot) < len(keys) {
			return keys[slot], nil
		}
		return src.AccessToken(ctx, "gemini")
	}
}

// NewGeminiOAuth builds the Gemini provider in OAuth mode: the
// credential comes from keyFn (static keys + the OAuth token, via
// GeminiOAuthKeyFunc), not from a key ring. The provider is only built
// while it has at least one credential — a key, a connection, or both.
func NewGeminiOAuth(name, baseURL string, keyFn func(context.Context) (string, error)) *openAICompatible {
	p := &openAICompatible{
		name:    name,
		baseURL: baseURL,
		models:  nil, // discovered at startup, like the key provider
		client:  DefaultClient(),
		keyFn:   keyFn,
	}
	return p
}

// Package provider is the only place that knows how to talk to an upstream
// AI provider.
//
// Every provider implements the same Provider interface. The router and the
// server only ever use that interface, so adding a new provider means adding
// one new file in this package — nothing else changes.
package provider

import (
	"context"
	"errors"
	"fmt"
	"net/http"
)

// Message is one turn of a chat conversation.
type Message struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// ChatRequest is Meguri's internal, provider-neutral chat request.
type ChatRequest struct {
	Model       string
	Messages    []Message
	Temperature *float64
	MaxTokens   *int
	Stream      bool
}

// Usage counts tokens reported by the upstream, when it reports any.
type Usage struct {
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`
	TotalTokens      int `json:"total_tokens"`
}

// ChatResponse is Meguri's internal, provider-neutral chat response.
type ChatResponse struct {
	Model    string
	Content  string
	Usage    Usage
	Provider string // name of the upstream that served this response
}

// StreamChunk is one piece of a streaming response.
type StreamChunk struct {
	Content string
	Done    bool
	Usage   *Usage
	// Model is the concrete model serving this chunk, filled in by the
	// router (providers leave it empty).
	Model string
}

// Provider is the contract every upstream implements.
type Provider interface {
	// Name is the provider's config name (e.g. "groq").
	Name() string
	// Models lists the model IDs this provider serves.
	Models() []string
	// Chat performs one non-streaming chat completion.
	Chat(ctx context.Context, req ChatRequest) (ChatResponse, error)
	// ChatStream performs a streaming chat completion, calling fn for
	// each chunk. fn receives a final chunk with Done=true.
	ChatStream(ctx context.Context, req ChatRequest, fn func(StreamChunk) error) error
}

// ModelDiscoverer is implemented by providers that can fetch their model
// list from the upstream. The main command uses it to keep the list fresh;
// the router only ever reads Models().
type ModelDiscoverer interface {
	Provider
	// DiscoverModels asks the upstream for its current model list and
	// returns the chat models it serves. It does not change the
	// provider's list — the caller decides what to do with it.
	DiscoverModels(ctx context.Context) ([]string, error)
	// SetModels replaces the model list, e.g. with freshly discovered
	// models.
	SetModels(models []string)
}

// DiscoveryReporter is implemented by providers that remember their
// last discovery failure, so the dashboard can say why a provider has
// no models (e.g. its key was rejected) instead of showing an empty
// list. It is optional: the router type-asserts for it.
type DiscoveryReporter interface {
	// LastDiscoveryError returns the last model-discovery failure, or
	// nil when the last fetch succeeded (or none ran yet).
	LastDiscoveryError() error
}

// StatusError is an upstream failure that carries an HTTP status code so the
// router can decide whether another provider is worth trying. A StatusCode
// of 0 means the request never reached the upstream (network error).
type StatusError struct {
	StatusCode int
	Body       string
}

func (e *StatusError) Error() string {
	if e.StatusCode == 0 {
		return fmt.Sprintf("upstream error: %s", e.Body)
	}
	return fmt.Sprintf("upstream error: HTTP %d: %s", e.StatusCode, e.Body)
}

// Retryable reports whether the failure is worth retrying on another
// provider/key: auth errors (401/403 — this provider's key is bad, but the
// next provider has its own key), rate limits (429), server errors (5xx)
// and network errors. Other 4xx errors are request errors that would
// repeat on the next provider, so they fail fast.
func (e *StatusError) Retryable() bool {
	return e.StatusCode == http.StatusUnauthorized ||
		e.StatusCode == http.StatusForbidden ||
		e.StatusCode == http.StatusTooManyRequests ||
		(e.StatusCode >= 500 && e.StatusCode <= 599) ||
		e.StatusCode == 0
}

// IsRetryable reports whether err is a retryable upstream failure.
func IsRetryable(err error) bool {
	var se *StatusError
	if ok := errors.As(err, &se); ok {
		return se.Retryable()
	}
	return false
}

// StatusCodeOf extracts the HTTP status code from err, or 0.
func StatusCodeOf(err error) int {
	var se *StatusError
	if ok := errors.As(err, &se); ok {
		return se.StatusCode
	}
	return 0
}

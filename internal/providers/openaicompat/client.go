// Package openaicompat is the shared OpenAI-compatible client reused by
// most providers: chat completions, GET /v1/models, and error mapping.
// Providers that speak another wire format (Anthropic) do not use it.
package openaicompat

import (
	"context"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/21xthSerenade/meguri/internal/providers"
	"github.com/21xthSerenade/meguri/internal/providers/httpx"
)

// Config builds an OpenAI-compatible client.
type Config struct {
	Name    string
	BaseURL string // API root, e.g. "https://api.openai.com/v1"
	Keys    []string
	Models  []providers.ModelInfo
	// KeyFn, when set, supplies the credential instead of the key ring
	// (OAuth providers, whose token refreshes).
	KeyFn func(ctx context.Context) (string, error)
	// Headers are sent on every request alongside auth.
	Headers map[string]string
	// HTTP overrides the HTTP client (tests inject httptest clients).
	HTTP *http.Client
	// OptionalAuth, when true, allows requests without any credential
	// (local servers such as Ollama need no API key).
	OptionalAuth bool
}

// Client speaks the OpenAI chat-completions wire format against one
// base URL. It implements providers.ChatBackend.
type Client struct {
	name    string
	baseURL string
	mu      sync.RWMutex
	models  []providers.ModelInfo
	keys    []string
	counter atomic.Uint64
	keyFn   func(ctx context.Context) (string, error)
	headers map[string]string
	http    *httpx.Client
	lastErr error
	// optionalAuth allows credential-less requests (local servers).
	optionalAuth bool
}

// New builds a Client. An empty BaseURL is left empty; callers pass the
// provider's real default before New.
func New(cfg Config) *Client {
	h := cfg.HTTP
	if h == nil {
		h = httpx.DefaultClient()
	}
	return &Client{
		name:         cfg.Name,
		baseURL:      strings.TrimSuffix(cfg.BaseURL, "/"),
		models:       append([]providers.ModelInfo(nil), cfg.Models...),
		keys:         append([]string(nil), cfg.Keys...),
		keyFn:        cfg.KeyFn,
		headers:      cfg.Headers,
		optionalAuth: cfg.OptionalAuth,
		http:         &httpx.Client{HTTP: h, Retries: httpx.MaxRetries},
	}
}

// Name returns the provider name this client serves.
func (c *Client) Name() string { return c.name }

// BaseURL returns the API root in use.
func (c *Client) BaseURL() string { return c.baseURL }

// HasCredential reports whether any credential is configured.
func (c *Client) HasCredential() bool {
	if c.keyFn != nil {
		return true
	}
	for _, k := range c.keys {
		if strings.TrimSpace(k) != "" {
			return true
		}
	}
	return false
}

// Models returns the current model list (a copy).
func (c *Client) Models() []providers.ModelInfo {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return append([]providers.ModelInfo(nil), c.models...)
}

// SetModels replaces the model list.
func (c *Client) SetModels(models []providers.ModelInfo) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.models = append([]providers.ModelInfo(nil), models...)
}

// LastError returns the last upstream failure, or nil.
func (c *Client) LastError() error {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.lastErr
}

func (c *Client) setErr(err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.lastErr = err
}

// nextKey returns the next API key round-robin, or the OAuth token.
func (c *Client) nextKey(ctx context.Context) (string, error) {
	if c.keyFn != nil {
		return c.keyFn(ctx)
	}
	if len(c.keys) == 0 {
		if c.optionalAuth {
			return "", nil
		}
		return "", &providers.StatusError{StatusCode: 401, Body: "no API key configured"}
	}
	n := c.counter.Add(1) - 1
	return c.keys[n%uint64(len(c.keys))], nil
}

func (c *Client) authHeaders(ctx context.Context) (map[string]string, error) {
	key, err := c.nextKey(ctx)
	if err != nil {
		return nil, err
	}
	h := map[string]string{}
	if key != "" {
		h["Authorization"] = "Bearer " + key
	}
	for k, v := range c.headers {
		h[k] = v
	}
	return h, nil
}

// Test performs a cheap authenticated call: GET {baseURL}/models.
func (c *Client) Test(ctx context.Context) error {
	_, err := c.DiscoverModels(ctx)
	c.setErr(err)
	return err
}

// SetHTTP replaces the HTTP client (tests inject httptest clients).
func (c *Client) SetHTTP(h *http.Client) {
	c.http = &httpx.Client{HTTP: h, Retries: httpx.MaxRetries}
}

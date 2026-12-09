package anthropic

import (
	"context"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/21xthSerenade/meguri/internal/providers"
	"github.com/21xthSerenade/meguri/internal/providers/httpx"
)

// anthropicVersion is the API version header Anthropic requires.
const anthropicVersion = "2023-06-01"

// Client speaks Anthropic's Messages API and implements
// providers.ChatBackend. In bearer mode (Claude Code OAuth) it
// authenticates with a fresh token per request plus extra headers, and
// prepends SystemPrefix to the system prompt.
type Client struct {
	name         string
	baseURL      string
	mu           sync.RWMutex
	models       []providers.ModelInfo
	keys         []string
	counter      atomic.Uint64
	bearer       func(ctx context.Context) (string, error)
	extraHeaders map[string]string
	// SystemPrefix, when set, is prepended to the system prompt
	// (Claude Code OAuth gating).
	SystemPrefix string
	http         *httpx.Client
	lastErr      error
}

// NewClient builds an API-key Anthropic client.
func newClient(baseURL string, keys []string, cfg providers.Config) *Client {
	return &Client{
		name:    "anthropic",
		baseURL: strings.TrimSuffix(baseURL, "/"),
		models:  append([]providers.ModelInfo(nil), StaticModels...),
		keys:    keys,
		http:    &httpx.Client{HTTP: httpx.DefaultClient(), Retries: httpx.MaxRetries},
	}
}

// NewBearerClient builds a bearer-token (OAuth) Anthropic client, used
// by the Claude Code provider. token must supply a fresh access token
// per request.
func NewBearerClient(name, baseURL string, token func(ctx context.Context) (string, error), extraHeaders map[string]string, models []providers.ModelInfo, systemPrefix string) *Client {
	if strings.TrimSpace(baseURL) == "" {
		baseURL = DefaultBaseURL
	}
	return &Client{
		name:         name,
		baseURL:      strings.TrimSuffix(baseURL, "/"),
		models:       append([]providers.ModelInfo(nil), models...),
		bearer:       token,
		extraHeaders: extraHeaders,
		SystemPrefix: systemPrefix,
		http:         &httpx.Client{HTTP: httpx.DefaultClient(), Retries: httpx.MaxRetries},
	}
}

// Name returns the provider name this client serves.
func (c *Client) Name() string { return c.name }

// HasCredential reports whether any credential is configured.
func (c *Client) HasCredential() bool {
	if c.bearer != nil {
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

func (c *Client) setErr(err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.lastErr = err
}

// LastError returns the last upstream failure, or nil.
func (c *Client) LastError() error {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.lastErr
}

// authHeaders builds the auth headers for one request.
func (c *Client) authHeaders(ctx context.Context) (map[string]string, error) {
	if c.bearer != nil {
		token, err := c.bearer(ctx)
		if err != nil {
			return nil, err
		}
		h := map[string]string{
			"Authorization":     "Bearer " + token,
			"anthropic-version": anthropicVersion,
		}
		for k, v := range c.extraHeaders {
			h[k] = v
		}
		return h, nil
	}
	if len(c.keys) == 0 {
		return nil, &providers.StatusError{StatusCode: 401, Body: "no API key configured"}
	}
	n := c.counter.Add(1) - 1
	return map[string]string{
		"x-api-key":         c.keys[n%uint64(len(c.keys))],
		"anthropic-version": anthropicVersion,
	}, nil
}

// DiscoverModels asks Anthropic for its current model list
// (GET {baseURL}/v1/models). Bearer-mode providers have a static list
// and never discover.
func (c *Client) DiscoverModels(ctx context.Context) ([]providers.ModelInfo, error) {
	if c.bearer != nil {
		return nil, &providers.StatusError{StatusCode: 0, Body: "provider " + c.name + ": model list is static, discovery is not supported"}
	}
	headers, err := c.authHeaders(ctx)
	if err != nil {
		c.setErr(err)
		return nil, err
	}
	resp, err := c.http.Get(ctx, c.baseURL+"/v1/models", headers)
	if err != nil {
		c.setErr(err)
		return nil, err
	}
	var out struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := httpx.DecodeJSON(resp, &out); err != nil {
		c.setErr(err)
		return nil, err
	}
	known := make(map[string]providers.ModelInfo, len(c.models))
	for _, m := range c.Models() {
		known[m.ID] = m
	}
	var models []providers.ModelInfo
	for _, m := range out.Data {
		id := strings.TrimSpace(m.ID)
		if id == "" {
			continue
		}
		if prev, ok := known[id]; ok {
			models = append(models, prev)
			continue
		}
		models = append(models, providers.ModelInfo{ID: id, Capabilities: []providers.Capability{providers.CapChat}})
	}
	if len(models) == 0 {
		err := &providers.StatusError{StatusCode: 0, Body: "provider " + c.name + " returned no usable models"}
		c.setErr(err)
		return nil, err
	}
	c.setErr(nil)
	return models, nil
}

// Test performs a cheap authenticated call: GET /v1/models.
func (c *Client) Test(ctx context.Context) error {
	_, err := c.DiscoverModels(ctx)
	c.setErr(err)
	return err
}

// Compile-time check: Client implements providers.ChatBackend.
var _ providers.ChatBackend = (*Client)(nil)

// SetHTTP replaces the HTTP client (tests inject httptest clients).
func (c *Client) SetHTTP(h *http.Client) {
	c.http = &httpx.Client{HTTP: h, Retries: httpx.MaxRetries}
}

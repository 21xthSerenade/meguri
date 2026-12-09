package httpx

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"
)

// DefaultTimeout is the per-request timeout for upstream calls.
const DefaultTimeout = 120 * time.Second

// MaxRetries is the number of extra attempts for retryable failures
// (429 / 5xx / network) on the SAME provider before giving up. The
// router, not the client, decides whether to try another provider.
const MaxRetries = 2

// DefaultClient returns the shared HTTP client for upstream calls.
func DefaultClient() *http.Client {
	return &http.Client{Timeout: DefaultTimeout}
}

// Client wraps an *http.Client with retry and custom headers.
type Client struct {
	HTTP    *http.Client
	Headers map[string]string
	// Retries overrides MaxRetries when >= 0.
	Retries int
}

// New returns a Client with the default HTTP client.
func New() *Client {
	return &Client{HTTP: DefaultClient(), Retries: MaxRetries}
}

// Do performs req, retrying retryable failures with a short backoff.
// The request body, when present, must be replayable: callers pass it
// as bytes so retries can re-send it.
func (c *Client) Do(ctx context.Context, method, url string, headers map[string]string, body []byte) (*http.Response, error) {
	retries := c.Retries
	if retries < 0 {
		retries = 0
	}
	var lastErr error
	for attempt := 0; attempt <= retries; attempt++ {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(time.Duration(attempt) * 500 * time.Millisecond):
			}
		}
		var rd io.Reader
		if body != nil {
			rd = bytes.NewReader(body)
		}
		req, err := http.NewRequestWithContext(ctx, method, url, rd)
		if err != nil {
			return nil, fmt.Errorf("build request: %w", err)
		}
		for k, v := range c.Headers {
			req.Header.Set(k, v)
		}
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		resp, err := c.HTTP.Do(req)
		if err != nil {
			lastErr = MapError(nil, err)
			continue
		}
		if resp.StatusCode >= 200 && resp.StatusCode < 300 {
			return resp, nil
		}
		mapped := MapError(resp, nil)
		resp.Body.Close()
		lastErr = mapped
		if !IsRetryableStatus(resp.StatusCode) {
			return nil, lastErr
		}
		// 401/403 are retryable across providers, never by re-sending
		// the same key: stop here and let the router move on.
		if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
			return nil, lastErr
		}
	}
	return nil, lastErr
}

// PostJSON sends payload as JSON and returns the response. The caller
// must close resp.Body. Non-2xx responses come back as *StatusError.
func (c *Client) PostJSON(ctx context.Context, url string, headers map[string]string, payload any) (*http.Response, error) {
	var body bytes.Buffer
	if err := json.NewEncoder(&body).Encode(payload); err != nil {
		return nil, fmt.Errorf("encode request: %w", err)
	}
	h := map[string]string{"Content-Type": "application/json"}
	for k, v := range headers {
		h[k] = v
	}
	return c.Do(ctx, http.MethodPost, url, h, body.Bytes())
}

// Get performs a GET with headers.
func (c *Client) Get(ctx context.Context, url string, headers map[string]string) (*http.Response, error) {
	return c.Do(ctx, http.MethodGet, url, headers, nil)
}

// DecodeJSON decodes a successful response body into v and closes it.
func DecodeJSON(resp *http.Response, v any) error {
	defer resp.Body.Close()
	if err := json.NewDecoder(resp.Body).Decode(v); err != nil {
		return fmt.Errorf("decode response: %w", err)
	}
	return nil
}

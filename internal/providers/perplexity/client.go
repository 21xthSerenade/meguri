// Package perplexity is the Perplexity Search API client.
//
// Perplexity is the one provider in the registry that offers a real
// search backend (CapSearch): POST https://api.perplexity.ai/search
// returns ranked web results (title, URL, snippet, dates) with no
// generated answer — the retrieval route, as opposed to the
// search-grounded chat completions (sonar models) that generate an
// answer with citations. See the Perplexity Search API docs
// (docs.perplexity.ai/docs/search/quickstart, fetched 2026-12-10):
// the request takes "query" (string, or up to 5 strings) and
// "max_results" (1-20, default 10; 1-50 for people search), and the
// response carries "id" plus "results" with title/url/snippet and
// optional date/last_updated.
//
// The Search API lives at the API root, NOT under the /v1 chat base
// URL, so it cannot go through the shared OpenAI-compatible client.
// This package wraps that client for chat (delegating Chat, Embed
// and Transcribe unchanged) and implements Search itself.
package perplexity

import (
	"context"
	"net/http"
	"strings"

	"github.com/21xthSerenade/meguri/internal/providers"
	"github.com/21xthSerenade/meguri/internal/providers/httpx"
	"github.com/21xthSerenade/meguri/internal/providers/openaicompat"
)

// DefaultSearchURL is the Perplexity Search API endpoint. It is a
// fixed Perplexity endpoint: a custom chat BaseURL for the account
// does not move it.
const DefaultSearchURL = "https://api.perplexity.ai/search"

// Config builds a Client.
type Config struct {
	// Chat is the OpenAI-compatible chat client for this account
	// (base URL https://api.perplexity.ai/v1). Required.
	Chat *openaicompat.Client
	// APIKey is the Perplexity API key (pplx-...).
	APIKey string
	// TokenFn, when set, supplies the credential instead of APIKey.
	TokenFn func(ctx context.Context) (string, error)
	// HTTP overrides the HTTP client for search requests (tests
	// inject httptest clients). Nil means the default client.
	HTTP *http.Client
	// SearchURL overrides the Search API endpoint (tests inject a
	// fake upstream). "" means DefaultSearchURL.
	SearchURL string
}

// Client wraps the OpenAI-compatible chat client and adds the
// Perplexity Search API.
type Client struct {
	chat      *openaicompat.Client
	apiKey    string
	tokenFn   func(ctx context.Context) (string, error)
	http      *httpx.Client
	searchURL string
}

// New builds a Client. Chat is required; a nil Chat panics, like a
// nil backend would anywhere else in the registry.
func New(cfg Config) *Client {
	if cfg.Chat == nil {
		panic("perplexity: Chat client is required")
	}
	h := cfg.HTTP
	if h == nil {
		h = httpx.DefaultClient()
	}
	searchURL := cfg.SearchURL
	if searchURL == "" {
		searchURL = DefaultSearchURL
	}
	return &Client{
		chat:      cfg.Chat,
		apiKey:    cfg.APIKey,
		tokenFn:   cfg.TokenFn,
		http:      &httpx.Client{HTTP: h, Retries: httpx.MaxRetries},
		searchURL: strings.TrimSuffix(searchURL, "/"),
	}
}

// Chat delegates to the OpenAI-compatible chat client.
func (c *Client) Chat(ctx context.Context, req providers.ChatRequest) (providers.ChatResponse, error) {
	return c.chat.Chat(ctx, req)
}

// ChatStream delegates to the OpenAI-compatible chat client.
func (c *Client) ChatStream(ctx context.Context, req providers.ChatRequest, fn func(providers.StreamChunk) error) error {
	return c.chat.ChatStream(ctx, req, fn)
}

// DiscoverModels delegates to the OpenAI-compatible chat client.
func (c *Client) DiscoverModels(ctx context.Context) ([]providers.ModelInfo, error) {
	return c.chat.DiscoverModels(ctx)
}

// Test delegates to the OpenAI-compatible chat client.
func (c *Client) Test(ctx context.Context) error {
	return c.chat.Test(ctx)
}

// HasCredential reports whether any credential is configured.
func (c *Client) HasCredential() bool {
	if c.tokenFn != nil {
		return true
	}
	if strings.TrimSpace(c.apiKey) != "" {
		return true
	}
	return c.chat.HasCredential()
}

// Embed delegates to the OpenAI-compatible client so wrapping
// Perplexity does not regress /v1/embeddings.
func (c *Client) Embed(ctx context.Context, req providers.EmbeddingRequest) (providers.EmbeddingResponse, error) {
	return c.chat.Embed(ctx, req)
}

// Transcribe delegates to the OpenAI-compatible client so wrapping
// Perplexity does not regress /v1/audio/transcriptions.
func (c *Client) Transcribe(ctx context.Context, req providers.TranscriptionRequest) (providers.TranscriptionResponse, error) {
	return c.chat.Transcribe(ctx, req)
}

func (c *Client) nextKey(ctx context.Context) (string, error) {
	if c.tokenFn != nil {
		return c.tokenFn(ctx)
	}
	if strings.TrimSpace(c.apiKey) != "" {
		return c.apiKey, nil
	}
	return "", &providers.StatusError{StatusCode: 401, Body: "no API key configured"}
}

// Search performs POST {searchURL} (Perplexity Search API) and
// returns the ranked web results. max_results is clamped to the
// documented range (1-20, 1-50 for people search) instead of
// rejected, so a client asking for 100 still gets a real answer.
func (c *Client) Search(ctx context.Context, req providers.SearchRequest) (providers.SearchResponse, error) {
	maxResults := req.MaxResults
	if maxResults <= 0 {
		maxResults = 10
	}
	limit := 20
	if req.SearchType == "people" {
		limit = 50
	}
	if maxResults > limit {
		maxResults = limit
	}
	key, err := c.nextKey(ctx)
	if err != nil {
		return providers.SearchResponse{}, err
	}
	body := map[string]any{"query": req.Query, "max_results": maxResults}
	if req.SearchType != "" {
		body["search_type"] = req.SearchType
	}
	headers := map[string]string{"Authorization": "Bearer " + key}
	resp, err := c.http.PostJSON(ctx, c.searchURL, headers, body)
	if err != nil {
		return providers.SearchResponse{}, err
	}
	var out struct {
		ID      string `json:"id"`
		Results []struct {
			Title       string `json:"title"`
			URL         string `json:"url"`
			Snippet     string `json:"snippet"`
			Date        string `json:"date"`
			LastUpdated string `json:"last_updated"`
		} `json:"results"`
	}
	if err := httpx.DecodeJSON(resp, &out); err != nil {
		return providers.SearchResponse{}, err
	}
	results := make([]providers.SearchResult, 0, len(out.Results))
	for _, r := range out.Results {
		results = append(results, providers.SearchResult{
			Title: r.Title, URL: r.URL, Snippet: r.Snippet,
			Date: r.Date, LastUpdated: r.LastUpdated,
		})
	}
	return providers.SearchResponse{ID: out.ID, Results: results}, nil
}

// SearchURL returns the Search API endpoint in use (tests).
func (c *Client) SearchURL() string { return c.searchURL }

// Compile-time checks: the wrapper keeps every backend contract the
// inner OpenAI-compatible client had, and adds Search.
var (
	_ providers.ChatBackend          = (*Client)(nil)
	_ providers.SearchBackend        = (*Client)(nil)
	_ providers.EmbeddingBackend     = (*Client)(nil)
	_ providers.TranscriptionBackend = (*Client)(nil)
)

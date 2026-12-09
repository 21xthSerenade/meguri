package pricing

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"
)

// ErrNoMachineReadablePrice means the official pricing page was reached
// but carries no machine-readable price. The price stays UNKNOWN; the
// page is a human document, not a pricing API. Callers must not fall
// back to guessing.
var ErrNoMachineReadablePrice = errors.New("official pricing page has no machine-readable price")

// Source is one provider's official price source: its pricing API when
// one exists, otherwise its official pricing page.
type Source interface {
	// ProviderID is the provider this source prices, e.g. "openai".
	ProviderID() string
	// Kind is "api" for a machine-readable pricing API, "page" for a
	// human pricing page.
	Kind() string
	// URL is the official source URL.
	URL() string
	// Fetch returns live prices. It returns
	// ErrNoMachineReadablePrice when the source cannot supply any.
	Fetch(ctx context.Context) ([]ModelPrice, error)
}

// PageSource is a Source backed by an official pricing page. Fetch
// verifies the page is reachable and reports that no machine-readable
// price exists, so Sync can record the check without inventing a price.
type PageSource struct {
	providerID string
	url        string
	http       *http.Client
}

// NewPageSource builds a PageSource for a provider's pricing page.
func NewPageSource(providerID, url string) *PageSource {
	return &PageSource{providerID: providerID, url: url, http: &http.Client{Timeout: 30 * time.Second}}
}

// NewPageSourceWithClient is NewPageSource with an injected HTTP client (tests).
func NewPageSourceWithClient(providerID, url string, client *http.Client) *PageSource {
	return &PageSource{providerID: providerID, url: url, http: client}
}

func (s *PageSource) ProviderID() string { return s.providerID }
func (s *PageSource) Kind() string       { return "page" }
func (s *PageSource) URL() string        { return s.url }

// Fetch checks the pricing page is reachable, then reports that it
// carries no machine-readable price.
func (s *PageSource) Fetch(ctx context.Context) ([]ModelPrice, error) {
	if s.url == "" {
		return nil, fmt.Errorf("provider %s: no official pricing source known", s.providerID)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.url, nil)
	if err != nil {
		return nil, err
	}
	resp, err := s.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("pricing page %s: HTTP %d", s.url, resp.StatusCode)
	}
	return nil, ErrNoMachineReadablePrice
}

// jsonPriceDoc is the wire shape JSONSource understands:
// {"models":[{"id":"...","input":1.25,"cached_input":0.15,"output":4.25}]}
// Prices are USD per 1M tokens.
type jsonPriceDoc struct {
	Models []struct {
		ID          string  `json:"id"`
		Input       float64 `json:"input"`
		CachedInput float64 `json:"cached_input"`
		Output      float64 `json:"output"`
	} `json:"models"`
}

// JSONSource is a Source backed by a machine-readable pricing API that
// serves jsonPriceDoc. No built-in provider ships one today; it exists
// for providers (or custom providers) that expose one.
type JSONSource struct {
	providerID string
	url        string
	http       *http.Client
}

// NewJSONSource builds a JSONSource.
func NewJSONSource(providerID, url string) *JSONSource {
	return &JSONSource{providerID: providerID, url: url, http: &http.Client{Timeout: 30 * time.Second}}
}

// NewJSONSourceWithClient is NewJSONSource with an injected client (tests).
func NewJSONSourceWithClient(providerID, url string, client *http.Client) *JSONSource {
	return &JSONSource{providerID: providerID, url: url, http: client}
}

func (s *JSONSource) ProviderID() string { return s.providerID }
func (s *JSONSource) Kind() string       { return "api" }
func (s *JSONSource) URL() string        { return s.url }

// Fetch downloads the pricing document and returns its prices.
func (s *JSONSource) Fetch(ctx context.Context) ([]ModelPrice, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.url, nil)
	if err != nil {
		return nil, err
	}
	resp, err := s.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("pricing api %s: HTTP %d", s.url, resp.StatusCode)
	}
	var doc jsonPriceDoc
	if err := json.NewDecoder(resp.Body).Decode(&doc); err != nil {
		return nil, fmt.Errorf("decode pricing document: %w", err)
	}
	now := time.Now()
	out := make([]ModelPrice, 0, len(doc.Models))
	for _, m := range doc.Models {
		if m.ID == "" {
			continue
		}
		out = append(out, ModelPrice{ModelID: m.ID, Price: Price{
			Input: m.Input, CachedInput: m.CachedInput, Output: m.Output,
			Known: true, Source: s.url, UpdatedAt: now,
		}})
	}
	return out, nil
}

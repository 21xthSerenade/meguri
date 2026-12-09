package pricing

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// OpenRouterSource fetches live prices from OpenRouter's public
// models API (B13/A17): GET https://openrouter.ai/api/v1/models
// returns one entry per model with pricing.prompt / pricing.completion
// as USD per token (strings). Verified live 2026-12-09: the endpoint
// answers without an API key and carries the pricing fields. Prices
// are converted to USD per 1M tokens. Models are keyed by their
// OpenRouter id (e.g. "openai/gpt-4o"); the same id on another
// provider is a different price row (the store keys by provider+model).
type OpenRouterSource struct {
	providerID string
	url        string
	http       *http.Client
}

// NewOpenRouterSource builds the source for the openrouter provider.
func NewOpenRouterSource(providerID string) *OpenRouterSource {
	return &OpenRouterSource{providerID: providerID, url: "https://openrouter.ai/api/v1/models", http: &http.Client{Timeout: 30 * time.Second}}
}

// NewOpenRouterSourceWithClient is NewOpenRouterSource with an injected HTTP client (tests).
func NewOpenRouterSourceWithClient(providerID, url string, client *http.Client) *OpenRouterSource {
	return &OpenRouterSource{providerID: providerID, url: url, http: client}
}

func (s *OpenRouterSource) ProviderID() string { return s.providerID }
func (s *OpenRouterSource) Kind() string       { return "api" }
func (s *OpenRouterSource) URL() string        { return s.url }

type openRouterModelsDoc struct {
	Data []struct {
		ID      string `json:"id"`
		Pricing struct {
			Prompt     json.RawMessage `json:"prompt"`
			Completion json.RawMessage `json:"completion"`
		} `json:"pricing"`
	} `json:"data"`
}

// parsePerToken parses a JSON number or a JSON string holding a number.
func parsePerToken(raw json.RawMessage) (float64, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return 0, nil
	}
	if f, err := strconv.ParseFloat(string(raw), 64); err == nil {
		return f, nil
	}
	var str string
	if err := json.Unmarshal(raw, &str); err != nil {
		return 0, err
	}
	str = strings.TrimSpace(str)
	if str == "" {
		return 0, nil
	}
	return strconv.ParseFloat(str, 64)
}

// Fetch downloads the model catalog and returns live prices.
func (s *OpenRouterSource) Fetch(ctx context.Context) ([]ModelPrice, error) {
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
		return nil, fmt.Errorf("openrouter models api %s: HTTP %d", s.url, resp.StatusCode)
	}
	var doc openRouterModelsDoc
	if err := json.NewDecoder(resp.Body).Decode(&doc); err != nil {
		return nil, fmt.Errorf("decode openrouter models: %w", err)
	}
	now := time.Now()
	out := make([]ModelPrice, 0, len(doc.Data))
	for _, m := range doc.Data {
		if m.ID == "" {
			continue
		}
		prompt, err := parsePerToken(m.Pricing.Prompt)
		if err != nil {
			continue
		}
		completion, err := parsePerToken(m.Pricing.Completion)
		if err != nil {
			continue
		}
		out = append(out, ModelPrice{ModelID: m.ID, Price: Price{
			Input: prompt * 1_000_000, Output: completion * 1_000_000,
			Known: true, Source: s.url, UpdatedAt: now,
		}})
	}
	return out, nil
}

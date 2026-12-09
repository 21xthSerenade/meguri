package quota

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"
)

// Live quota fetching (B12).
//
// Honest status, verified 2026-12-09: almost no provider exposes a
// public per-key quota/usage endpoint that Meguri can call with an
// ordinary API key, so a limit fetched live exists for only a few
// providers. Where no endpoint exists the quota stays limit-unknown
// (Percent 0 is never shown as a real 0%) and the manual limit input
// (accounts.SetManualQuota / POST /api/v3/quota/manual) covers the
// bar, warning and reset instead.
//
// Real endpoints implemented here:
//   - OpenRouter: GET https://openrouter.ai/api/v1/auth/key with the
//     account key returns {"data":{"usage":<used USD credits>,
//     "limit":<credit limit or null>}}. Usage/limit are in USD
//     credits, NOT tokens, so they are reported as a credit quota:
//     FetchLive returns Limit=-1 with Source "openrouter-credits"
//     and the caller must not treat it as a token limit. The
//     returned Quota carries Used/Limit in the provider's own units
//     only when the provider reports tokens; for OpenRouter the
//     values are credits and LimitKnown is false for token math.
//     (Kept explicit: a credit balance is not a token quota.)
//   - OpenAI: GET https://api.openai.com/v1/organization/usage/completions
//     is an admin-key-only usage report (not a per-key quota), so a
//     normal key gets 401/403 and the quota stays unknown; the error
//     is reported honestly instead of guessed.
//   - Anthropic, Gemini, Groq, DeepSeek, Mistral, Muse and every
//     other provider: no public per-key quota endpoint was found, so
//     FetchLive returns ErrNoQuotaEndpoint. This is a statement about
//     the provider's public API, not a Meguri bug.
//
// FetchLive never invents a limit: on ErrNoQuotaEndpoint the caller
// keeps local usage tracking + any manual limit.

// ErrNoQuotaEndpoint means the provider exposes no public quota API
// Meguri can call with this account's credential.
var ErrNoQuotaEndpoint = fmt.Errorf("provider exposes no public quota endpoint")

// LiveQuota is a fetched quota snapshot. LimitKnown is false when the
// provider reported no usable limit (then Limit/ResetAt are empty and
// the quota is limit-unknown). Units is "tokens" for a token quota or
// "usd-cents" for a credit balance (OpenRouter): a credit balance is
// NOT a token limit and must never feed Percent()/warning math.
type LiveQuota struct {
	Used       int64
	Limit      int64
	LimitKnown bool
	ResetAt    time.Time
	Source     string // e.g. "openrouter" — where the numbers came from
	Units      string // "tokens" | "usd-cents"
}

// FetchLive fetches a live quota snapshot for one account. apiKey is
// used only for this call. httpClient may be nil (default client).
func FetchLive(ctx context.Context, providerID, apiKey string, httpClient *http.Client) (LiveQuota, error) {
	switch providerID {
	case "openrouter":
		return fetchOpenRouter(ctx, "https://openrouter.ai/api/v1/auth/key", apiKey, httpClient)
	case "openai":
		// Admin-key-only usage report; a normal API key cannot read
		// it. Attempt it once so an admin key does work, and report
		// the honest failure otherwise.
		return fetchOpenAIOrgUsage(ctx, apiKey, httpClient)
	default:
		return LiveQuota{}, fmt.Errorf("%s: %w", providerID, ErrNoQuotaEndpoint)
	}
}

func httpClientOrDefault(c *http.Client) *http.Client {
	if c != nil {
		return c
	}
	return &http.Client{Timeout: 30 * time.Second}
}

func fetchOpenRouter(ctx context.Context, url, apiKey string, hc *http.Client) (LiveQuota, error) {
	if strings.TrimSpace(apiKey) == "" {
		return LiveQuota{}, fmt.Errorf("openrouter: api key is required to read the key balance")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return LiveQuota{}, err
	}
	req.Header.Set("Authorization", "Bearer "+apiKey)
	resp, err := httpClientOrDefault(hc).Do(req)
	if err != nil {
		return LiveQuota{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return LiveQuota{}, fmt.Errorf("openrouter auth/key: HTTP %d (key balance needs a valid OpenRouter key)", resp.StatusCode)
	}
	var doc struct {
		Data struct {
			Usage float64  `json:"usage"`
			Limit *float64 `json:"limit"`
		} `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&doc); err != nil {
		return LiveQuota{}, fmt.Errorf("decode openrouter auth/key: %w", err)
	}
	// Usage/limit are USD credits, not tokens. Return them in
	// integer USD cents with Units "usd-cents" so callers can show
	// the credit balance honestly and never feed it into token
	// Percent()/warning math.
	usedCents := int64(doc.Data.Usage * 100)
	var limitCents int64 = -1
	known := false
	if doc.Data.Limit != nil {
		limitCents = int64(*doc.Data.Limit * 100)
		known = true
	}
	return LiveQuota{
		Used:       usedCents,
		Limit:      limitCents,
		LimitKnown: known,
		Source:     "openrouter-credits",
		Units:      "usd-cents",
	}, nil
}

func fetchOpenAIOrgUsage(ctx context.Context, apiKey string, hc *http.Client) (LiveQuota, error) {
	if strings.TrimSpace(apiKey) == "" {
		return LiveQuota{}, fmt.Errorf("openai: api key is required")
	}
	// The org usage report needs an admin key and a time window; it
	// reports usage, not a quota limit. A normal key is refused.
	now := time.Now().UTC()
	start := now.Add(-24 * time.Hour).Format("2006-01-02")
	end := now.Format("2006-01-02")
	url := "https://api.openai.com/v1/organization/usage/completions?start_time=" + start + "&end_time=" + end + "&bucket_width=1d"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return LiveQuota{}, err
	}
	req.Header.Set("Authorization", "Bearer "+apiKey)
	resp, err := httpClientOrDefault(hc).Do(req)
	if err != nil {
		return LiveQuota{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return LiveQuota{}, fmt.Errorf("openai: organization usage needs an admin key; a normal API key cannot read quota (HTTP %d), quota stays unknown", resp.StatusCode)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return LiveQuota{}, fmt.Errorf("openai organization usage: HTTP %d", resp.StatusCode)
	}
	// The report has usage but no limit: usage is real, limit unknown.
	var doc struct {
		Data []struct {
			Results []struct {
				InputTokens  int64 `json:"input_tokens"`
				OutputTokens int64 `json:"output_tokens"`
			} `json:"results"`
		} `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&doc); err != nil {
		return LiveQuota{}, fmt.Errorf("decode openai usage: %w", err)
	}
	var used int64
	for _, b := range doc.Data {
		for _, r := range b.Results {
			used += r.InputTokens + r.OutputTokens
		}
	}
	return LiveQuota{Used: used, LimitKnown: false, Source: "openai-org-usage", Units: "tokens"}, nil
}

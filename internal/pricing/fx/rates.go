// Package fx provides live USD -> IDR and USD -> JPY exchange rates
// for the single-currency money display (EN -> USD, ID -> IDR,
// JA -> JPY). Rates come from a free public FX API, are cached with a
// fetch time, and go stale instead of pretending to be live.
//
// The mockup example rate (Rp15.850 / ¥150) may be used ONLY as a
// last-resort stale fallback and must be marked stale, never presented
// as live.
package fx

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"
)

// ExampleIDR and ExampleJPY are the mockup example rates. They are a
// last-resort stale fallback only; any Rate built from them has
// Stale=true and Source set to ExampleSource.
const (
	ExampleIDR    = 15850.0
	ExampleJPY    = 150.0
	ExampleSource = "example-fallback (mockup rate, stale)"
)

// Rate is one FX snapshot: USD -> IDR and USD -> JPY.
type Rate struct {
	USDIDR    float64
	USDJPY    float64
	FetchedAt time.Time
	// Stale is true when the rate is not a fresh live fetch (cached
	// after a failed refresh, or the example fallback).
	Stale  bool
	Source string
}

// ExampleRate returns the mockup example rate, marked stale.
func ExampleRate() Rate {
	return Rate{USDIDR: ExampleIDR, USDJPY: ExampleJPY, FetchedAt: time.Now(), Stale: true, Source: ExampleSource}
}

// Fetcher fetches a live rate from one FX API.
type Fetcher interface {
	Fetch(ctx context.Context) (Rate, error)
	Source() string
}

// frankfurterResponse is the Frankfurter API shape:
// {"base":"USD","rates":{"IDR":...,"JPY":...}}.
type frankfurterResponse struct {
	Rates map[string]float64 `json:"rates"`
}

// FrankfurterFetcher fetches from api.frankfurter.dev (free, no key).
type FrankfurterFetcher struct {
	http    *http.Client
	baseURL string
}

// NewFrankfurterFetcher builds the primary FX fetcher.
func NewFrankfurterFetcher() *FrankfurterFetcher {
	return &FrankfurterFetcher{http: &http.Client{Timeout: 15 * time.Second}, baseURL: "https://api.frankfurter.dev"}
}

// NewFrankfurterFetcherWithClient injects an HTTP client (tests).
func NewFrankfurterFetcherWithClient(c *http.Client) *FrankfurterFetcher {
	return &FrankfurterFetcher{http: c, baseURL: "https://api.frankfurter.dev"}
}

// NewFrankfurterFetcherWithBaseURL injects client and base URL (tests).
func NewFrankfurterFetcherWithBaseURL(c *http.Client, baseURL string) *FrankfurterFetcher {
	return &FrankfurterFetcher{http: c, baseURL: baseURL}
}

// Source names the API.
func (f *FrankfurterFetcher) Source() string { return "https://api.frankfurter.dev" }

// Fetch returns the live USD->IDR and USD->JPY rates.
func (f *FrankfurterFetcher) Fetch(ctx context.Context) (Rate, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		f.baseURL+"/v1/latest?base=USD&symbols=IDR,JPY", nil)
	if err != nil {
		return Rate{}, err
	}
	resp, err := f.http.Do(req)
	if err != nil {
		return Rate{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return Rate{}, fmt.Errorf("frankfurter: HTTP %d", resp.StatusCode)
	}
	var doc frankfurterResponse
	if err := json.NewDecoder(resp.Body).Decode(&doc); err != nil {
		return Rate{}, fmt.Errorf("decode fx rates: %w", err)
	}
	idr, ok1 := doc.Rates["IDR"]
	jpy, ok2 := doc.Rates["JPY"]
	if !ok1 || !ok2 {
		return Rate{}, errors.New("frankfurter: missing IDR or JPY rate")
	}
	return Rate{USDIDR: idr, USDJPY: jpy, FetchedAt: time.Now(), Source: f.Source()}, nil
}

// exchangeRateResponse is the exchangerate-api.com v4 shape.
type exchangeRateResponse struct {
	Rates map[string]float64 `json:"rates"`
}

// ExchangeRateAPIFetcher is the fallback FX fetcher
// (api.exchangerate-api.com, free, no key).
type ExchangeRateAPIFetcher struct {
	http    *http.Client
	baseURL string
}

// NewExchangeRateAPIFetcher builds the fallback FX fetcher.
func NewExchangeRateAPIFetcher() *ExchangeRateAPIFetcher {
	return &ExchangeRateAPIFetcher{http: &http.Client{Timeout: 15 * time.Second}, baseURL: "https://api.exchangerate-api.com"}
}

// NewExchangeRateAPIFetcherWithClient injects an HTTP client (tests).
func NewExchangeRateAPIFetcherWithClient(c *http.Client) *ExchangeRateAPIFetcher {
	return &ExchangeRateAPIFetcher{http: c, baseURL: "https://api.exchangerate-api.com"}
}

// NewExchangeRateAPIFetcherWithBaseURL injects client and base URL (tests).
func NewExchangeRateAPIFetcherWithBaseURL(c *http.Client, baseURL string) *ExchangeRateAPIFetcher {
	return &ExchangeRateAPIFetcher{http: c, baseURL: baseURL}
}

// Source names the API.
func (f *ExchangeRateAPIFetcher) Source() string { return "https://api.exchangerate-api.com" }

// Fetch returns the live USD->IDR and USD->JPY rates.
func (f *ExchangeRateAPIFetcher) Fetch(ctx context.Context) (Rate, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		f.baseURL+"/v4/latest/USD", nil)
	if err != nil {
		return Rate{}, err
	}
	resp, err := f.http.Do(req)
	if err != nil {
		return Rate{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return Rate{}, fmt.Errorf("exchangerate-api: HTTP %d", resp.StatusCode)
	}
	var doc exchangeRateResponse
	if err := json.NewDecoder(resp.Body).Decode(&doc); err != nil {
		return Rate{}, fmt.Errorf("decode fx rates: %w", err)
	}
	idr, ok1 := doc.Rates["IDR"]
	jpy, ok2 := doc.Rates["JPY"]
	if !ok1 || !ok2 {
		return Rate{}, errors.New("exchangerate-api: missing IDR or JPY rate")
	}
	return Rate{USDIDR: idr, USDJPY: jpy, FetchedAt: time.Now(), Source: f.Source()}, nil
}

// Service fetches live FX rates with cache + stale marking.
type Service struct {
	store    Store
	fetchers []Fetcher
}

// NewService builds an FX service. Fetchers are tried in order.
func NewService(store Store, fetchers ...Fetcher) *Service {
	return &Service{store: store, fetchers: fetchers}
}

// DefaultService builds the service with the two public fetchers.
func DefaultService(store Store) *Service {
	return NewService(store, NewFrankfurterFetcher(), NewExchangeRateAPIFetcher())
}

// Latest returns the best available rate: a fresh live fetch when the
// network works, the last cached rate marked stale when it does not,
// and the example rate marked stale when nothing is cached at all.
func (s *Service) Latest(ctx context.Context) Rate {
	for _, f := range s.fetchers {
		if r, err := f.Fetch(ctx); err == nil {
			_ = s.store.SaveRate(ctx, r)
			return r
		}
	}
	if cached, ok, _ := s.store.GetRate(ctx); ok {
		cached.Stale = true
		return cached
	}
	return ExampleRate()
}

// Cached returns the last stored rate without fetching.
func (s *Service) Cached(ctx context.Context) (Rate, bool) {
	r, ok, _ := s.store.GetRate(ctx)
	return r, ok
}

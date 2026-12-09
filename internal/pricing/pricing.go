// Package pricing holds live prices per provider and per model.
//
// Rule (GOAL.md, "Harga live wajib sync"): a price is live or it is
// UNKNOWN. Prices come from a provider's official pricing API or its
// official pricing page, are stored with their fetch time, and are
// refreshed periodically. No price is ever invented or guessed.
package pricing

import (
	"context"
	"sync"
	"time"
)

// Price is the per-1M-token price of one model, in USD.
type Price struct {
	Input       float64 // USD per 1M input tokens
	CachedInput float64 // USD per 1M cached input tokens (0 when the provider has no cache pricing)
	Output      float64 // USD per 1M output tokens
	// Known is false when no official source has supplied a price yet.
	Known bool
	// Source is the official URL the price came from.
	Source string
	// UpdatedAt is when the price was last fetched live.
	UpdatedAt time.Time
	// Manual is true when the price came from a user-entered manual
	// override or a documented manual/default source (B13), never
	// from a live pricing API. The dashboard must show it as manual.
	Manual bool
}

// Unknown returns a Price that openly carries no price.
func Unknown(source string) Price {
	return Price{Known: false, Source: source, UpdatedAt: time.Now()}
}

// ModelPrice pairs a model ID with its live price.
type ModelPrice struct {
	ModelID string
	Price   Price
}

// Store persists prices. The SQLite implementation lives in
// internal/db (another agent owns it); this package only defines the
// contract, and ships an in-memory store for tests and offline use.
type Store interface {
	GetPrice(ctx context.Context, providerID, modelID string) (Price, bool, error)
	SavePrice(ctx context.Context, providerID, modelID string, p Price) error
	ListPrices(ctx context.Context, providerID string) (map[string]Price, error)
}

// MemoryStore is an in-memory Store.
type MemoryStore struct {
	mu     sync.RWMutex
	prices map[string]map[string]Price
}

// NewMemoryStore returns an empty in-memory price store.
func NewMemoryStore() *MemoryStore {
	return &MemoryStore{prices: make(map[string]map[string]Price)}
}

// GetPrice returns the stored price for a model, if any.
func (s *MemoryStore) GetPrice(_ context.Context, providerID, modelID string) (Price, bool, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	byModel, ok := s.prices[providerID]
	if !ok {
		return Price{}, false, nil
	}
	p, ok := byModel[modelID]
	return p, ok, nil
}

// SavePrice stores a price.
func (s *MemoryStore) SavePrice(_ context.Context, providerID, modelID string, p Price) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	byModel, ok := s.prices[providerID]
	if !ok {
		byModel = make(map[string]Price)
		s.prices[providerID] = byModel
	}
	byModel[modelID] = p
	return nil
}

// ListPrices returns all stored prices for a provider.
func (s *MemoryStore) ListPrices(_ context.Context, providerID string) (map[string]Price, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make(map[string]Price, len(s.prices[providerID]))
	for id, p := range s.prices[providerID] {
		out[id] = p
	}
	return out, nil
}

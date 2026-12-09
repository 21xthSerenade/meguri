package fx

import (
	"context"
	"sync"
)

// Store persists the last fetched FX rate. The SQLite implementation
// lives in internal/db (another agent owns it); this is the contract
// plus an in-memory store for tests and offline use.
type Store interface {
	GetRate(ctx context.Context) (Rate, bool, error)
	SaveRate(ctx context.Context, r Rate) error
}

// MemoryStore is an in-memory FX store.
type MemoryStore struct {
	mu   sync.RWMutex
	rate Rate
	has  bool
}

// NewMemoryStore returns an empty in-memory FX store.
func NewMemoryStore() *MemoryStore { return &MemoryStore{} }

// GetRate returns the stored rate, if any.
func (s *MemoryStore) GetRate(_ context.Context) (Rate, bool, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.rate, s.has, nil
}

// SaveRate stores a rate.
func (s *MemoryStore) SaveRate(_ context.Context, r Rate) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.rate = r
	s.has = true
	return nil
}

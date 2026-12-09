// Package modelsync auto-syncs each provider's model list from the
// provider's own API: on connect, on app start, periodically, and on
// manual Refresh. New models appear, removed models are marked
// Deprecated, and the last fetched list is cached so the app works
// offline. The static list in each provider folder is only a fallback
// when the fetch fails — never the only source.
package modelsync

import (
	"context"
	"sync"
	"time"

	"github.com/21xthSerenade/meguri/internal/providers"
)

// CachedList is one provider's last fetched model list.
type CachedList struct {
	Models    []providers.ModelInfo
	FetchedAt time.Time
}

// Store persists cached model lists. The SQLite implementation lives in
// internal/db (another agent owns it); this package only defines the
// contract, and ships an in-memory store for tests and offline use.
type Store interface {
	GetModels(ctx context.Context, providerID string) (CachedList, bool, error)
	SaveModels(ctx context.Context, providerID string, list CachedList) error
}

// MemoryStore is an in-memory Store.
type MemoryStore struct {
	mu    sync.RWMutex
	lists map[string]CachedList
}

// NewMemoryStore returns an empty in-memory model store.
func NewMemoryStore() *MemoryStore {
	return &MemoryStore{lists: make(map[string]CachedList)}
}

// GetModels returns the cached list for a provider, if any.
func (s *MemoryStore) GetModels(_ context.Context, providerID string) (CachedList, bool, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	l, ok := s.lists[providerID]
	return l, ok, nil
}

// SaveModels stores a provider's model list.
func (s *MemoryStore) SaveModels(_ context.Context, providerID string, list CachedList) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.lists[providerID] = list
	return nil
}

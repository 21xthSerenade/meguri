// Package store keeps Meguri's runtime state on disk: per-provider usage
// counts and the recent request log shown on the dashboard.
//
// It is deliberately boring file-backed JSON, not a database — Meguri is a
// local tool, and the state file is small.
package store

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"

	"github.com/21xthSerenade/meguri/internal/router"
)

// MaxLogEntries caps how many recent attempts are kept.
const MaxLogEntries = 100

// ProviderUsage counts requests per provider.
type ProviderUsage struct {
	Requests int `json:"requests"`
	Errors   int `json:"errors"`
	Tokens   int `json:"tokens"`
}

type state struct {
	Usage map[string]*ProviderUsage `json:"usage"`
	Log   []router.Attempt          `json:"log"`
}

// Store is a goroutine-safe, file-persisted usage + log store.
type Store struct {
	mu   sync.Mutex
	path string
	st   state
}

// New opens the store at path, loading existing state if the file exists.
func New(path string) (*Store, error) {
	s := &Store{path: path, st: state{Usage: make(map[string]*ProviderUsage)}}
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return s, nil
		}
		return nil, err
	}
	if err := json.Unmarshal(raw, &s.st); err != nil {
		return nil, err
	}
	if s.st.Usage == nil {
		s.st.Usage = make(map[string]*ProviderUsage)
	}
	return s, nil
}

// Record logs one upstream attempt and updates the usage counters. tokens
// is the total tokens reported by the upstream for this request (0 when
// unknown).
func (s *Store) Record(a router.Attempt, tokens int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	u := s.st.Usage[a.Provider]
	if u == nil {
		u = &ProviderUsage{}
		s.st.Usage[a.Provider] = u
	}
	u.Requests++
	u.Tokens += tokens
	if a.Status == "error" {
		u.Errors++
	}
	s.st.Log = append(s.st.Log, a)
	if len(s.st.Log) > MaxLogEntries {
		s.st.Log = s.st.Log[len(s.st.Log)-MaxLogEntries:]
	}
	s.saveLocked()
}

// AddTokens adds tokens to a provider's usage counter without touching
// the request/error counts (used when a response reports usage after the
// attempt was already recorded).
func (s *Store) AddTokens(provider string, tokens int) {
	if tokens <= 0 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	u := s.st.Usage[provider]
	if u == nil {
		u = &ProviderUsage{}
		s.st.Usage[provider] = u
	}
	u.Tokens += tokens
	s.saveLocked()
}

// Usage returns a copy of the per-provider usage counters.
func (s *Store) Usage() map[string]ProviderUsage {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make(map[string]ProviderUsage, len(s.st.Usage))
	for k, v := range s.st.Usage {
		out[k] = *v
	}
	return out
}

// Log returns a copy of the recent attempts, newest last.
// It never returns nil, so the JSON encoding is always an array ([]),
// never null — the dashboard reads .length on it.
func (s *Store) Log() []router.Attempt {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]router.Attempt, 0, len(s.st.Log))
	return append(out, s.st.Log...)
}

func (s *Store) saveLocked() {
	raw, err := json.Marshal(s.st)
	if err != nil {
		return
	}
	_ = os.MkdirAll(filepath.Dir(s.path), 0o755)
	_ = os.WriteFile(s.path, raw, 0o600)
}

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
	"time"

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

// ModelUsage counts requests per concrete model (provider + model id).
// It is keyed by provider, then model id, so model ids containing "/"
// (e.g. openai/gpt-oss-120b) never collide.
type ModelUsage struct {
	Requests int `json:"requests"`
	Errors   int `json:"errors"`
	Tokens   int `json:"tokens"`
}

type state struct {
	Usage map[string]*ProviderUsage `json:"usage"`
	// Models holds per-model usage: provider -> model -> counters.
	Models map[string]map[string]*ModelUsage `json:"models,omitempty"`
	// UsageDay is the calendar day (server local time, YYYY-MM-DD) the
	// usage counters belong to. Counters reset when the day changes.
	UsageDay string           `json:"usage_day"`
	Log      []router.Attempt `json:"log"`
}

// Store is a goroutine-safe, file-persisted usage + log store.
type Store struct {
	mu   sync.Mutex
	path string
	st   state
	// now returns the current time; overrideable in tests to simulate a
	// day change. Defaults to time.Now.
	now func() time.Time
}

// New opens the store at path, loading existing state if the file exists.
// Counters from a previous day are reset (the request log is kept).
func New(path string) (*Store, error) {
	s := &Store{
		path: path,
		st: state{
			Usage:  make(map[string]*ProviderUsage),
			Models: make(map[string]map[string]*ModelUsage),
		},
		now: time.Now,
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			s.st.UsageDay = s.today()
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
	if s.st.Models == nil {
		s.st.Models = make(map[string]map[string]*ModelUsage)
	}
	s.resetIfNewDayLocked()
	return s, nil
}

// today returns the current calendar day in server local time.
func (s *Store) today() string {
	return s.now().Format("2006-01-02")
}

// resetIfNewDayLocked clears the usage counters when the stored day is
// strictly before today — i.e. a new calendar day has begun. A stored day
// in the future (clock skew, or a state file from another machine) is
// kept, never wiped. The request log is history, not usage, so it is kept.
// Callers must hold s.mu.
func (s *Store) resetIfNewDayLocked() {
	today := s.today()
	if s.st.UsageDay != "" && s.st.UsageDay >= today {
		return
	}
	s.st.Usage = make(map[string]*ProviderUsage)
	s.st.Models = make(map[string]map[string]*ModelUsage)
	s.st.UsageDay = today
	s.saveLocked()
}

// Record logs one upstream attempt and updates the usage counters. tokens
// is the total tokens reported by the upstream for this request (0 when
// unknown).
func (s *Store) Record(a router.Attempt, tokens int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.resetIfNewDayLocked()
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
	if a.Model != "" {
		m := s.modelLocked(a.Provider, a.Model)
		m.Requests++
		m.Tokens += tokens
		if a.Status == "error" {
			m.Errors++
		}
	}
	s.st.Log = append(s.st.Log, a)
	if len(s.st.Log) > MaxLogEntries {
		s.st.Log = s.st.Log[len(s.st.Log)-MaxLogEntries:]
	}
	s.saveLocked()
}

// modelLocked returns the per-model counter for provider+model, creating
// it when missing. Callers must hold s.mu.
func (s *Store) modelLocked(provider, model string) *ModelUsage {
	byModel := s.st.Models[provider]
	if byModel == nil {
		byModel = make(map[string]*ModelUsage)
		s.st.Models[provider] = byModel
	}
	m := byModel[model]
	if m == nil {
		m = &ModelUsage{}
		byModel[model] = m
	}
	return m
}

// AddTokens adds tokens to a provider's and a concrete model's usage
// counters without touching the request/error counts (used when a
// response reports usage after the attempt was already recorded).
func (s *Store) AddTokens(provider, model string, tokens int) {
	if tokens <= 0 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.resetIfNewDayLocked()
	u := s.st.Usage[provider]
	if u == nil {
		u = &ProviderUsage{}
		s.st.Usage[provider] = u
	}
	u.Tokens += tokens
	if model != "" {
		s.modelLocked(provider, model).Tokens += tokens
	}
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

// ModelUsage returns a deep copy of the per-model usage counters:
// provider -> model -> counters.
func (s *Store) ModelUsage() map[string]map[string]ModelUsage {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make(map[string]map[string]ModelUsage, len(s.st.Models))
	for p, byModel := range s.st.Models {
		cp := make(map[string]ModelUsage, len(byModel))
		for m, v := range byModel {
			cp[m] = *v
		}
		out[p] = cp
	}
	return out
}

// UsageDay returns the calendar day the counters belong to (YYYY-MM-DD,
// server local time).
func (s *Store) UsageDay() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.st.UsageDay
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

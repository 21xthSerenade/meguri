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

	"github.com/21xthSerenade/meguri/internal/provider"
	"github.com/21xthSerenade/meguri/internal/router"
)

// MaxLogEntries caps how many recent attempts are kept.
const MaxLogEntries = 100

// MaxHistoryDays caps how many past calendar days of usage are kept, so
// the dashboard can answer Today / 7D / 30D ranges.
const MaxHistoryDays = 30

// ProviderUsage counts requests per provider.
type ProviderUsage struct {
	Requests         int `json:"requests"`
	Errors           int `json:"errors"`
	Tokens           int `json:"tokens"`
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`
}

// ModelUsage counts requests per concrete model (provider + model id).
// It is keyed by provider, then model id, so model ids containing "/"
// (e.g. openai/gpt-oss-120b) never collide.
type ModelUsage struct {
	Requests         int `json:"requests"`
	Errors           int `json:"errors"`
	Tokens           int `json:"tokens"`
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`
}

// dayState is one finished calendar day's usage counters.
type dayState struct {
	Usage  map[string]*ProviderUsage         `json:"usage"`
	Models map[string]map[string]*ModelUsage `json:"models,omitempty"`
}

type state struct {
	Usage map[string]*ProviderUsage `json:"usage"`
	// Models holds per-model usage: provider -> model -> counters.
	Models map[string]map[string]*ModelUsage `json:"models,omitempty"`
	// UsageDay is the calendar day (server local time, YYYY-MM-DD) the
	// usage counters belong to. Counters reset when the day changes.
	UsageDay string `json:"usage_day"`
	// History holds finished days' counters, so the dashboard can show
	// 7D/30D ranges. At most MaxHistoryDays days are kept.
	History map[string]*dayState `json:"history,omitempty"`
	Log     []router.Attempt     `json:"log"`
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
// Counters from a previous day are archived into history (the request
// log is kept).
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

// resetIfNewDayLocked archives the finished day's counters into history
// and clears the current counters when a new calendar day has begun. A
// stored day in the future (clock skew, or a state file from another
// machine) is kept, never wiped. The request log is history, not usage,
// so it is kept. Callers must hold s.mu.
func (s *Store) resetIfNewDayLocked() {
	today := s.today()
	if s.st.UsageDay == "" {
		s.st.UsageDay = today
		return
	}
	if s.st.UsageDay >= today {
		return
	}
	if s.st.History == nil {
		s.st.History = make(map[string]*dayState)
	}
	s.st.History[s.st.UsageDay] = &dayState{Usage: s.st.Usage, Models: s.st.Models}
	cutoff := s.now().AddDate(0, 0, -(MaxHistoryDays - 1)).Format("2006-01-02")
	for day := range s.st.History {
		if day < cutoff {
			delete(s.st.History, day)
		}
	}
	s.st.Usage = make(map[string]*ProviderUsage)
	s.st.Models = make(map[string]map[string]*ModelUsage)
	s.st.UsageDay = today
	s.saveLocked()
}

// Record logs one upstream attempt and updates the request/error
// counters. Token counts are added separately by AddTokens, once the
// upstream reports usage for the request.
func (s *Store) Record(a router.Attempt) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.resetIfNewDayLocked()
	u := s.st.Usage[a.Provider]
	if u == nil {
		u = &ProviderUsage{}
		s.st.Usage[a.Provider] = u
	}
	u.Requests++
	if a.Status == "error" {
		u.Errors++
	}
	if a.Model != "" {
		m := s.modelLocked(a.Provider, a.Model)
		m.Requests++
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

// AddTokens adds one response's token usage to a provider's and a
// concrete model's counters, split into prompt and completion tokens.
// When the upstream reports no total, prompt + completion is used as
// the total. A zero report adds nothing.
func (s *Store) AddTokens(providerName, model string, u provider.Usage) {
	total := u.TotalTokens
	if total <= 0 {
		total = u.PromptTokens + u.CompletionTokens
	}
	if total <= 0 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.resetIfNewDayLocked()
	pu := s.st.Usage[providerName]
	if pu == nil {
		pu = &ProviderUsage{}
		s.st.Usage[providerName] = pu
	}
	pu.Tokens += total
	pu.PromptTokens += u.PromptTokens
	pu.CompletionTokens += u.CompletionTokens
	if model != "" {
		m := s.modelLocked(providerName, model)
		m.Tokens += total
		m.PromptTokens += u.PromptTokens
		m.CompletionTokens += u.CompletionTokens
	}
	s.saveLocked()
}

// rangeDays returns the calendar days (YYYY-MM-DD, server local time)
// covered by a range: "today" is just today, "7d" today + the previous
// 6 days, "30d" today + the previous 29. Anything else means today.
func rangeDays(now time.Time, r string) []string {
	days := 1
	switch r {
	case "7d":
		days = 7
	case "30d":
		days = 30
	}
	out := make([]string, 0, days)
	for i := days - 1; i >= 0; i-- {
		out = append(out, now.AddDate(0, 0, -i).Format("2006-01-02"))
	}
	return out
}

// UsageRange returns aggregated per-provider counters for the range:
// "today" (default), "7d" or "30d".
func (s *Store) UsageRange(r string) map[string]ProviderUsage {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make(map[string]ProviderUsage)
	for _, day := range rangeDays(s.now(), r) {
		var src map[string]*ProviderUsage
		if day == s.st.UsageDay {
			src = s.st.Usage
		} else if h := s.st.History[day]; h != nil {
			src = h.Usage
		} else {
			continue
		}
		for k, v := range src {
			agg := out[k]
			agg.Requests += v.Requests
			agg.Errors += v.Errors
			agg.Tokens += v.Tokens
			agg.PromptTokens += v.PromptTokens
			agg.CompletionTokens += v.CompletionTokens
			out[k] = agg
		}
	}
	return out
}

// ModelUsageRange returns aggregated per-model counters for the range:
// "today" (default), "7d" or "30d".
func (s *Store) ModelUsageRange(r string) map[string]map[string]ModelUsage {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make(map[string]map[string]ModelUsage)
	for _, day := range rangeDays(s.now(), r) {
		var src map[string]map[string]*ModelUsage
		if day == s.st.UsageDay {
			src = s.st.Models
		} else if h := s.st.History[day]; h != nil {
			src = h.Models
		} else {
			continue
		}
		for p, byModel := range src {
			cp := out[p]
			if cp == nil {
				cp = make(map[string]ModelUsage)
				out[p] = cp
			}
			for m, v := range byModel {
				agg := cp[m]
				agg.Requests += v.Requests
				agg.Errors += v.Errors
				agg.Tokens += v.Tokens
				agg.PromptTokens += v.PromptTokens
				agg.CompletionTokens += v.CompletionTokens
				cp[m] = agg
			}
		}
	}
	return out
}

// Usage returns today's per-provider usage counters.
func (s *Store) Usage() map[string]ProviderUsage {
	return s.UsageRange("today")
}

// ModelUsage returns today's per-model usage counters:
// provider -> model -> counters.
func (s *Store) ModelUsage() map[string]map[string]ModelUsage {
	return s.ModelUsageRange("today")
}

// UsageDay returns the calendar day the counters belong to (YYYY-MM-DD,
// server local time).
func (s *Store) UsageDay() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.st.UsageDay
}

// ResetIn returns how long until the daily counters reset (midnight,
// server local time).
func (s *Store) ResetIn() time.Duration {
	now := s.now()
	midnight := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location()).AddDate(0, 0, 1)
	return midnight.Sub(now)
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

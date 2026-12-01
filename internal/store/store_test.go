package store

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/21xthSerenade/meguri/internal/provider"
	"github.com/21xthSerenade/meguri/internal/router"
)

func TestRecordAndPersist(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	s, err := New(path)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	s.Record(router.Attempt{Time: time.Now(), Provider: "groq", Model: "m", Status: "ok", LatencyMs: 42})
	s.Record(router.Attempt{Time: time.Now(), Provider: "groq", Model: "m", Status: "error", StatusCode: 429})
	s.AddTokens("groq", "m", provider.Usage{TotalTokens: 15})

	u := s.Usage()["groq"]
	if u.Requests != 2 || u.Errors != 1 || u.Tokens != 15 {
		t.Fatalf("usage = %+v", u)
	}
	if len(s.Log()) != 2 {
		t.Fatalf("log len = %d", len(s.Log()))
	}

	// Reload from disk: state must survive.
	s2, err := New(path)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if s2.Usage()["groq"].Requests != 2 {
		t.Fatalf("reloaded usage = %+v", s2.Usage())
	}
}

func TestLogCap(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	s, err := New(path)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	for i := 0; i < MaxLogEntries+10; i++ {
		s.Record(router.Attempt{Time: time.Now(), Provider: "p", Model: "m", Status: "ok"})
	}
	if len(s.Log()) != MaxLogEntries {
		t.Fatalf("log len = %d, want %d", len(s.Log()), MaxLogEntries)
	}
}

func TestEmptyLogIsNotNil(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	s, err := New(path)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	log := s.Log()
	if log == nil {
		t.Fatalf("Log() is nil, want empty non-nil slice (JSON must be [], not null)")
	}
	if len(log) != 0 {
		t.Fatalf("log len = %d, want 0", len(log))
	}
}

func TestPerModelUsage(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	s, err := New(path)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	now := time.Now()
	s.Record(router.Attempt{Time: now, Provider: "gemini", Model: "gemini-4-hydrogen", Status: "ok"})
	s.Record(router.Attempt{Time: now, Provider: "gemini", Model: "gemini-4-hydrogen", Status: "ok"})
	s.Record(router.Attempt{Time: now, Provider: "gemini", Model: "gemini-3.8-flash", Status: "error", StatusCode: 429})
	s.AddTokens("gemini", "gemini-4-hydrogen", provider.Usage{PromptTokens: 90, CompletionTokens: 30, TotalTokens: 120})
	s.AddTokens("gemini", "gemini-3.8-flash", provider.Usage{PromptTokens: 30, CompletionTokens: 10, TotalTokens: 40})

	mu := s.ModelUsage()
	h := mu["gemini"]["gemini-4-hydrogen"]
	if h.Requests != 2 || h.Tokens != 120 || h.Errors != 0 {
		t.Fatalf("hydrogen usage = %+v", h)
	}
	// The prompt/completion split is kept per model and per provider.
	if h.PromptTokens != 90 || h.CompletionTokens != 30 {
		t.Fatalf("hydrogen prompt/completion = %d/%d", h.PromptTokens, h.CompletionTokens)
	}
	f := mu["gemini"]["gemini-3.8-flash"]
	if f.Requests != 1 || f.Tokens != 40 || f.Errors != 1 {
		t.Fatalf("flash usage = %+v", f)
	}
	if f.PromptTokens != 30 || f.CompletionTokens != 10 {
		t.Fatalf("flash prompt/completion = %d/%d", f.PromptTokens, f.CompletionTokens)
	}
	// Provider counters still aggregate both models.
	if u := s.Usage()["gemini"]; u.Requests != 3 || u.Tokens != 160 || u.Errors != 1 {
		t.Fatalf("provider usage = %+v", u)
	}
	if u := s.Usage()["gemini"]; u.PromptTokens != 120 || u.CompletionTokens != 40 {
		t.Fatalf("provider prompt/completion = %d/%d", u.PromptTokens, u.CompletionTokens)
	}

	// Reload from disk: per-model usage must survive.
	s2, err := New(path)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if s2.ModelUsage()["gemini"]["gemini-4-hydrogen"].Tokens != 120 {
		t.Fatalf("reloaded model usage = %+v", s2.ModelUsage())
	}
}

func TestDailyReset(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	// Relative to today, so the test works on any date: day1 is today
	// at 23:00, day2 is tomorrow at 01:00 (across midnight).
	now := time.Now()
	day1 := time.Date(now.Year(), now.Month(), now.Day(), 23, 0, 0, 0, time.Local)
	s, err := New(path)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	s.now = func() time.Time { return day1 }
	s.Record(router.Attempt{Time: day1, Provider: "groq", Model: "m1", Status: "ok"})
	s.AddTokens("groq", "m1", provider.Usage{PromptTokens: 40, CompletionTokens: 10, TotalTokens: 50})
	if s.Usage()["groq"].Tokens != 50 {
		t.Fatalf("day1 tokens = %d", s.Usage()["groq"].Tokens)
	}

	// Next calendar day: counters reset, the request log is kept.
	day2 := day1.Add(2 * time.Hour)
	s.now = func() time.Time { return day2 }
	s.Record(router.Attempt{Time: day2, Provider: "groq", Model: "m1", Status: "ok"})
	if u := s.Usage()["groq"]; u.Requests != 1 || u.Tokens != 0 {
		t.Fatalf("after reset usage = %+v", u)
	}
	if m := s.ModelUsage()["groq"]["m1"]; m.Requests != 1 || m.Tokens != 0 {
		t.Fatalf("after reset model usage = %+v", m)
	}
	if len(s.Log()) != 2 {
		t.Fatalf("log len = %d, want 2 (log is kept across the reset)", len(s.Log()))
	}
	if s.UsageDay() != day2.Format("2006-01-02") {
		t.Fatalf("usage day = %q, want %q", s.UsageDay(), day2.Format("2006-01-02"))
	}

	// A store reopened on the new day keeps the fresh counters.
	s2, err := New(path)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if u := s2.Usage()["groq"]; u.Requests != 1 {
		t.Fatalf("reloaded usage = %+v", u)
	}
}

// TestAddTokensTotalFallback covers upstreams that report prompt and
// completion tokens but no total: prompt + completion becomes the total.
func TestAddTokensTotalFallback(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	s, err := New(path)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	s.AddTokens("groq", "m", provider.Usage{PromptTokens: 5, CompletionTokens: 3})
	if u := s.Usage()["groq"]; u.Tokens != 8 || u.PromptTokens != 5 || u.CompletionTokens != 3 {
		t.Fatalf("usage = %+v", u)
	}
	// A zero report adds nothing and creates no counters.
	s.AddTokens("groq", "m2", provider.Usage{})
	if _, ok := s.ModelUsage()["groq"]["m2"]; ok {
		t.Fatalf("zero usage created a model counter")
	}
}

// TestHistoryRange checks the daily history: the finished day is
// archived, "today" sees only the new day, "7d"/"30d" sum both days,
// and the history survives a reload. Dates are relative to the real
// today so the test works on any date.
func TestHistoryRange(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	now := time.Now()
	day1 := time.Date(now.Year(), now.Month(), now.Day(), 10, 0, 0, 0, time.Local)
	s, err := New(path)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	s.now = func() time.Time { return day1 }
	s.Record(router.Attempt{Time: day1, Provider: "groq", Model: "m1", Status: "ok"})
	s.AddTokens("groq", "m1", provider.Usage{PromptTokens: 40, CompletionTokens: 10, TotalTokens: 50})

	day2 := day1.AddDate(0, 0, 1)
	s.now = func() time.Time { return day2 }
	s.Record(router.Attempt{Time: day2, Provider: "groq", Model: "m1", Status: "ok"})
	s.AddTokens("groq", "m1", provider.Usage{PromptTokens: 20, CompletionTokens: 5, TotalTokens: 25})

	// Today: only day 2.
	if u := s.UsageRange("today")["groq"]; u.Requests != 1 || u.Tokens != 25 {
		t.Fatalf("today usage = %+v", u)
	}
	// 7d and 30d: both days summed.
	for _, r := range []string{"7d", "30d"} {
		u := s.UsageRange(r)["groq"]
		if u.Requests != 2 || u.Tokens != 75 || u.PromptTokens != 60 || u.CompletionTokens != 15 {
			t.Fatalf("%s usage = %+v", r, u)
		}
		m := s.ModelUsageRange(r)["groq"]["m1"]
		if m.Requests != 2 || m.Tokens != 75 {
			t.Fatalf("%s model usage = %+v", r, m)
		}
	}
	// Unknown range means today.
	if u := s.UsageRange("bogus")["groq"]; u.Tokens != 25 {
		t.Fatalf("bogus range usage = %+v", u)
	}

	// Reload from disk: history must survive.
	s2, err := New(path)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	s2.now = func() time.Time { return day2 }
	if u := s2.UsageRange("7d")["groq"]; u.Requests != 2 || u.Tokens != 75 {
		t.Fatalf("reloaded 7d usage = %+v", u)
	}
}

// TestHistoryPruned checks days older than the 30-day window are
// dropped when a new day is archived. Dates are relative to the real
// today so the test works on any date.
func TestHistoryPruned(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	now := time.Now()
	day1 := time.Date(now.Year(), now.Month(), now.Day(), 10, 0, 0, 0, time.Local)
	s, err := New(path)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	s.now = func() time.Time { return day1 }
	s.Record(router.Attempt{Time: day1, Provider: "groq", Model: "m1", Status: "ok"})
	s.AddTokens("groq", "m1", provider.Usage{TotalTokens: 50})

	// 40 days later: day 1 is outside the 30-day window.
	day2 := day1.AddDate(0, 0, 40)
	s.now = func() time.Time { return day2 }
	s.Record(router.Attempt{Time: day2, Provider: "groq", Model: "m1", Status: "ok"})
	s.AddTokens("groq", "m1", provider.Usage{TotalTokens: 25})
	if u := s.UsageRange("30d")["groq"]; u.Tokens != 25 {
		t.Fatalf("30d usage = %+v, want only the new day (old day pruned)", u)
	}
}

// TestResetIn checks the countdown to midnight with an injected clock.
func TestResetIn(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	s, err := New(path)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	s.now = func() time.Time { return time.Date(2026, 11, 30, 23, 0, 0, 0, time.Local) }
	d := s.ResetIn()
	if d <= 0 || d > time.Hour {
		t.Fatalf("ResetIn at 23:00 = %v, want (0, 1h]", d)
	}
	s.now = func() time.Time { return time.Date(2026, 11, 30, 0, 0, 0, 0, time.Local) }
	d = s.ResetIn()
	if d <= 23*time.Hour || d > 24*time.Hour {
		t.Fatalf("ResetIn at 00:00 = %v, want (23h, 24h]", d)
	}
}

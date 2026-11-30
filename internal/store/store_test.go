package store

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/21xthSerenade/meguri/internal/router"
)

func TestRecordAndPersist(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	s, err := New(path)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	s.Record(router.Attempt{Time: time.Now(), Provider: "groq", Model: "m", Status: "ok", LatencyMs: 42}, 0)
	s.Record(router.Attempt{Time: time.Now(), Provider: "groq", Model: "m", Status: "error", StatusCode: 429}, 0)
	s.AddTokens("groq", "m", 15)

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
		s.Record(router.Attempt{Time: time.Now(), Provider: "p", Model: "m", Status: "ok"}, 0)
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
	s.Record(router.Attempt{Time: now, Provider: "gemini", Model: "gemini-4-hydrogen", Status: "ok"}, 0)
	s.Record(router.Attempt{Time: now, Provider: "gemini", Model: "gemini-4-hydrogen", Status: "ok"}, 0)
	s.Record(router.Attempt{Time: now, Provider: "gemini", Model: "gemini-3.8-flash", Status: "error", StatusCode: 429}, 0)
	s.AddTokens("gemini", "gemini-4-hydrogen", 120)
	s.AddTokens("gemini", "gemini-3.8-flash", 40)

	mu := s.ModelUsage()
	h := mu["gemini"]["gemini-4-hydrogen"]
	if h.Requests != 2 || h.Tokens != 120 || h.Errors != 0 {
		t.Fatalf("hydrogen usage = %+v", h)
	}
	f := mu["gemini"]["gemini-3.8-flash"]
	if f.Requests != 1 || f.Tokens != 40 || f.Errors != 1 {
		t.Fatalf("flash usage = %+v", f)
	}
	// Provider counters still aggregate both models.
	if u := s.Usage()["gemini"]; u.Requests != 3 || u.Tokens != 160 || u.Errors != 1 {
		t.Fatalf("provider usage = %+v", u)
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
	day1 := time.Date(2026, 11, 30, 23, 0, 0, 0, time.Local)
	s, err := New(path)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	s.now = func() time.Time { return day1 }
	s.Record(router.Attempt{Time: day1, Provider: "groq", Model: "m1", Status: "ok"}, 0)
	s.AddTokens("groq", "m1", 50)
	if s.Usage()["groq"].Tokens != 50 {
		t.Fatalf("day1 tokens = %d", s.Usage()["groq"].Tokens)
	}

	// Next calendar day: counters reset, the request log is kept.
	day2 := time.Date(2026, 12, 1, 1, 0, 0, 0, time.Local)
	s.now = func() time.Time { return day2 }
	s.Record(router.Attempt{Time: day2, Provider: "groq", Model: "m1", Status: "ok"}, 0)
	if u := s.Usage()["groq"]; u.Requests != 1 || u.Tokens != 0 {
		t.Fatalf("after reset usage = %+v", u)
	}
	if m := s.ModelUsage()["groq"]["m1"]; m.Requests != 1 || m.Tokens != 0 {
		t.Fatalf("after reset model usage = %+v", m)
	}
	if len(s.Log()) != 2 {
		t.Fatalf("log len = %d, want 2 (log is kept across the reset)", len(s.Log()))
	}
	if s.UsageDay() != "2026-12-01" {
		t.Fatalf("usage day = %q", s.UsageDay())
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

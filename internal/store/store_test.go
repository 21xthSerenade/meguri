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
	s.AddTokens("groq", 15)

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

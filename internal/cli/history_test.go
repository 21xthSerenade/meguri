package cli

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestHistoryEmpty(t *testing.T) {
	h := NewHistory(filepath.Join(t.TempDir(), "chats.jsonl"))
	s, err := h.LastSession()
	if err != nil {
		t.Fatalf("LastSession: %v", err)
	}
	if s != nil {
		t.Errorf("expected no session, got %+v", s)
	}
}

func TestNewSessionIDUnique(t *testing.T) {
	now := time.Date(2026, 12, 1, 8, 10, 0, 0, time.UTC)
	seen := map[string]bool{}
	for i := 0; i < 100; i++ {
		id := NewSessionID(now)
		if seen[id] {
			t.Fatalf("duplicate session id %q from the same timestamp", id)
		}
		seen[id] = true
	}
}

func TestHistoryAppendAndResume(t *testing.T) {
	h := NewHistory(filepath.Join(t.TempDir(), "chats.jsonl"))
	now := time.Date(2026, 12, 1, 8, 10, 0, 0, time.UTC)
	sid := NewSessionID(now)

	recs := []Record{
		{Session: sid, Time: now, Role: "user", Model: "auto", Content: "Hello"},
		{Session: sid, Time: now, Role: "assistant", Model: "openai/gpt-oss-120b", Content: "Hi!",
			Usage: &Usage{PromptTokens: 10, CompletionTokens: 5, TotalTokens: 15}, Cost: 0.00001},
		{Session: sid, Time: now, Role: "user", Model: "auto", Content: "More"},
		{Session: sid, Time: now, Role: "assistant", Model: "openai/gpt-oss-120b", Content: "Sure.",
			Usage: &Usage{PromptTokens: 20, CompletionTokens: 10, TotalTokens: 30}, Cost: 0.00002},
	}
	for _, r := range recs {
		if err := h.Append(r); err != nil {
			t.Fatalf("Append: %v", err)
		}
	}

	s, err := h.LastSession()
	if err != nil {
		t.Fatalf("LastSession: %v", err)
	}
	if s == nil {
		t.Fatal("expected a session")
	}
	if s.ID != sid {
		t.Errorf("ID = %q, want %q", s.ID, sid)
	}
	if s.Count != 4 {
		t.Errorf("Count = %d, want 4", s.Count)
	}
	if len(s.Messages) != 4 || s.Messages[0].Content != "Hello" || s.Messages[3].Content != "Sure." {
		t.Errorf("Messages = %+v", s.Messages)
	}
	if s.Tokens != 45 {
		t.Errorf("Tokens = %d, want 45", s.Tokens)
	}
	if s.Cost < 0.000029 || s.Cost > 0.000031 {
		t.Errorf("Cost = %v, want ~0.00003", s.Cost)
	}
	if !s.Started.Equal(now) {
		t.Errorf("Started = %v, want %v", s.Started, now)
	}
}

func TestHistoryNewSessionSupersedes(t *testing.T) {
	h := NewHistory(filepath.Join(t.TempDir(), "chats.jsonl"))
	old := Record{Session: "20261130-100000", Time: time.Now(), Role: "user", Model: "auto", Content: "old"}
	new := Record{Session: "20261201-080000", Time: time.Now(), Role: "user", Model: "auto", Content: "new"}
	if err := h.Append(old); err != nil {
		t.Fatal(err)
	}
	if err := h.Append(new); err != nil {
		t.Fatal(err)
	}
	s, err := h.LastSession()
	if err != nil {
		t.Fatal(err)
	}
	if s.ID != "20261201-080000" || len(s.Messages) != 1 || s.Messages[0].Content != "new" {
		t.Errorf("LastSession = %+v", s)
	}
}

func TestHistoryCorruptLineSkipped(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "chats.jsonl")
	if err := os.WriteFile(path, []byte("not json at all\n{\"session\":\"s1\",\"ts\":\"2026-12-01T08:00:00Z\",\"role\":\"user\",\"model\":\"auto\",\"content\":\"ok\"}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	h := NewHistory(path)
	s, err := h.LastSession()
	if err != nil {
		t.Fatalf("LastSession: %v", err)
	}
	if s == nil || s.ID != "s1" || len(s.Messages) != 1 {
		t.Errorf("LastSession = %+v", s)
	}
}

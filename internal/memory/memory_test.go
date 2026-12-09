package memory

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/21xthSerenade/meguri/internal/db"
)

func testStore(t *testing.T) (*Store, context.Context) {
	t.Helper()
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })
	return NewStore(database), context.Background()
}

func mustCreate(t *testing.T, s *Store, ctx context.Context, kind, content string, importance float64) Memory {
	t.Helper()
	m, err := s.Create(ctx, Memory{Kind: kind, Content: content, Importance: importance})
	if err != nil {
		t.Fatalf("create %q: %v", content, err)
	}
	return m
}

func TestCRUD(t *testing.T) {
	s, ctx := testStore(t)
	m := mustCreate(t, s, ctx, "fact", "Arief prefers tea over coffee", 0.8)
	if m.ID == "" {
		t.Fatal("created memory has no id")
	}
	if m.Status != "active" || m.Source != "user" {
		t.Fatalf("defaults wrong: %+v", m)
	}
	got, err := s.Get(ctx, m.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Content != m.Content {
		t.Fatalf("get content = %q", got.Content)
	}
	// Invalid kind / empty content / bad importance are rejected.
	for _, bad := range []Memory{
		{Kind: "nope", Content: "x"},
		{Kind: "fact", Content: "   "},
		{Kind: "fact", Content: "x", Importance: 1.5},
		{Kind: "fact", Content: strings.Repeat("x", MaxContentChars+1)},
	} {
		if _, err := s.Create(ctx, bad); err == nil {
			t.Fatalf("create %+v should have failed", bad)
		}
	}
	// Update with event log.
	newContent := "Arief prefers iced tea over coffee"
	updated, before, err := s.Update(ctx, m.ID, Patch{Content: &newContent}, "user", "test")
	if err != nil {
		t.Fatal(err)
	}
	if updated.Content != newContent || before.Content != m.Content {
		t.Fatalf("update before/after wrong: %q -> %q", before.Content, updated.Content)
	}
	events, err := s.ListEvents(ctx, 50)
	if err != nil {
		t.Fatal(err)
	}
	foundUpdate := false
	for _, ev := range events {
		if ev.Action == "update" && ev.BeforeText == m.Content && ev.AfterText == newContent {
			foundUpdate = true
		}
	}
	if !foundUpdate {
		t.Fatalf("no update event with before/after; events = %+v", events)
	}
	// List with kind filter.
	list, err := s.List(ctx, ListFilter{Kind: "fact", Status: "active"})
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 {
		t.Fatalf("list fact = %d, want 1", len(list))
	}
}

func TestSearchRanking(t *testing.T) {
	s, ctx := testStore(t)
	plain := mustCreate(t, s, ctx, "fact", "Arief likes tea in the morning", 0.5)
	pinned := mustCreate(t, s, ctx, "fact", "Arief likes tea with lemon", 0.1)
	if _, _, err := s.Update(ctx, pinned.ID, Patch{Pinned: boolPtr(true)}, "user", "pin"); err != nil {
		t.Fatal(err)
	}
	_ = mustCreate(t, s, ctx, "fact", "The sky is blue today", 0.9)

	got, err := s.Search(ctx, "tea", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("search tea = %d, want 2", len(got))
	}
	// Pinned beats unpinned even with lower importance.
	if got[0].ID != pinned.ID {
		t.Fatalf("first = %q, want pinned %q", got[0].ID, pinned.ID)
	}
	if got[1].ID != plain.ID {
		t.Fatalf("second = %q, want %q", got[1].ID, plain.ID)
	}
	// No match for an unrelated query.
	got, err = s.Search(ctx, "zebra", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 0 {
		t.Fatalf("search zebra = %d, want 0", len(got))
	}
}

func TestArchiveNotDelete(t *testing.T) {
	s, ctx := testStore(t)
	m := mustCreate(t, s, ctx, "preference", "Dark theme please", 0.5)
	archived, err := s.Archive(ctx, m.ID, "user", "no longer wanted")
	if err != nil {
		t.Fatal(err)
	}
	if archived.Status != "archived" {
		t.Fatalf("status = %q, want archived", archived.Status)
	}
	// Still readable by id, still listed under status=archived.
	if _, err := s.Get(ctx, m.ID); err != nil {
		t.Fatalf("archived memory must still be readable: %v", err)
	}
	list, err := s.List(ctx, ListFilter{Status: "archived"})
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 {
		t.Fatalf("archived list = %d, want 1", len(list))
	}
	// ...but not in active search.
	got, err := s.Search(ctx, "theme", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 0 {
		t.Fatalf("archived memory still searchable: %d", len(got))
	}
	events, _ := s.ListEvents(ctx, 50)
	found := false
	for _, ev := range events {
		if ev.Action == "archive" && ev.MemoryID == m.ID {
			found = true
		}
	}
	if !found {
		t.Fatal("no archive event logged")
	}
}

func TestContextBudgetTruncation(t *testing.T) {
	s, ctx := testStore(t)
	long := strings.Repeat("word ", 400) // ~2000 chars, ~500 tokens
	mustCreate(t, s, ctx, "fact", long, 0.9)
	mustCreate(t, s, ctx, "fact", "short fact about tea", 0.5)

	b := NewContextBuilder(s, 100) // 100 tokens ≈ 400 chars
	block, included, err := b.Retrieve(ctx, "word")
	if err != nil {
		t.Fatal(err)
	}
	if block == "" || len(included) == 0 {
		t.Fatal("expected a truncated block, got nothing")
	}
	if EstimateTokens(block) > 100 {
		t.Fatalf("block = %d tokens, over budget 100", EstimateTokens(block))
	}
	if !strings.HasPrefix(block, ContextBlockHeader) {
		t.Fatalf("block missing header: %q", block[:80])
	}
	// A generous budget includes both memories.
	b2 := NewContextBuilder(s, 800)
	block2, included2, err := b2.Retrieve(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(included2) != 2 {
		t.Fatalf("generous budget included %d, want 2", len(included2))
	}
	if !strings.Contains(block2, "short fact about tea") {
		t.Fatalf("block missing short fact: %q", block2)
	}
	// No match means no block at all (callers skip injection).
	block3, _, err := b2.Retrieve(ctx, "zebra")
	if err != nil {
		t.Fatal(err)
	}
	if block3 != "" {
		t.Fatalf("no-match block should be empty, got %q", block3)
	}
}

func TestSettingsDefaults(t *testing.T) {
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	ctx := context.Background()
	svc := NewService(database)
	st, err := svc.Settings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !st.Enabled || st.ContextBudgetTokens != 800 || st.KeeperLLMEnabled || st.KeeperModel != "auto" {
		t.Fatalf("defaults wrong: %+v", st)
	}
	if err := svc.SaveSettings(ctx, Settings{Enabled: true, ContextBudgetTokens: 200, KeeperLLMEnabled: true, KeeperModel: "gpt-4o-mini"}); err != nil {
		t.Fatal(err)
	}
	st, err = svc.Settings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if st.ContextBudgetTokens != 200 || !st.KeeperLLMEnabled || st.KeeperModel != "gpt-4o-mini" {
		t.Fatalf("saved settings not read back: %+v", st)
	}
}

func TestExport(t *testing.T) {
	s, ctx := testStore(t)
	mustCreate(t, s, ctx, "fact", "one", 0.5)
	m := mustCreate(t, s, ctx, "person", "two", 0.5)
	if _, err := s.Archive(ctx, m.ID, "user", "test"); err != nil {
		t.Fatal(err)
	}
	out, err := s.Export(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(out) != 2 {
		t.Fatalf("export = %d, want 2 (archived included)", len(out))
	}
}

func TestStaleArchiveRule(t *testing.T) {
	s, ctx := testStore(t)
	old := mustCreate(t, s, ctx, "fact", "very old unimportant note", 0.1)
	// Backdate it 100 days via SQL (no API for that on purpose).
	_, err := s.DB().SQL().ExecContext(ctx,
		`UPDATE memories SET created_at = ?, updated_at = ? WHERE id = ?`,
		time.Now().AddDate(0, 0, -100).Format(time.RFC3339),
		time.Now().AddDate(0, 0, -100).Format(time.RFC3339), old.ID)
	if err != nil {
		t.Fatal(err)
	}
	k := NewKeeper(s)
	run, err := k.RunRules(ctx)
	if err != nil {
		t.Fatal(err)
	}
	// C3: the rules keeper proposes the archive, it never applies
	// it. The run reports one proposal and zero archived.
	if run.Proposals != 1 {
		t.Fatalf("proposals = %d, want 1", run.Proposals)
	}
	if run.Archived != 0 {
		t.Fatalf("archived = %d, want 0 (proposal-only)", run.Archived)
	}
	got, err := s.Get(ctx, old.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "active" {
		t.Fatalf("status = %q, want active before approval", got.Status)
	}
	// Approving the propose_archive archives it (not deleted).
	events, err := s.ListEvents(ctx, 50)
	if err != nil {
		t.Fatal(err)
	}
	var proposal MemoryEvent
	for _, ev := range events {
		if ev.Action == "propose_archive" {
			proposal = ev
		}
	}
	if proposal.ID == 0 {
		t.Fatalf("no propose_archive in %+v", events)
	}
	if err := k.ApplyProposal(ctx, proposal); err != nil {
		t.Fatal(err)
	}
	got, err = s.Get(ctx, old.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "archived" {
		t.Fatalf("status = %q, want archived (not deleted) after approval", got.Status)
	}
}

func boolPtr(b bool) *bool { return &b }

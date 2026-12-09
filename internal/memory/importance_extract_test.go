package memory

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/21xthSerenade/meguri/internal/db"
)

// C1: the UI's 1-5 slider scale converts to the backend 0-1 scale.
func TestNormalizeImportance(t *testing.T) {
	cases := []struct {
		in   float64
		want float64
		ok   bool
	}{
		{0, 0, true},
		{0.5, 0.5, true},
		{0.7, 0.7, true},
		{1, 1, true}, // 0-1 scale: 1.0 is the max
		{2, 0.25, true},
		{3, 0.5, true},
		{4, 0.75, true},
		{5, 1, true},
		{6, 0, false},
		{-1, 0, false},
		{5.5, 0, false},
	}
	for _, tc := range cases {
		got, err := NormalizeImportance(tc.in)
		if tc.ok && err != nil {
			t.Errorf("NormalizeImportance(%v): unexpected error %v", tc.in, err)
			continue
		}
		if !tc.ok && err == nil {
			t.Errorf("NormalizeImportance(%v) = %v, want an error", tc.in, got)
			continue
		}
		if tc.ok && got != tc.want {
			t.Errorf("NormalizeImportance(%v) = %v, want %v", tc.in, got, tc.want)
		}
	}
}

// C1: the JSON-literal rule — an integer literal is the 1-5 UI
// scale (so the UI's literal 3 becomes 0.5, and literal 1 becomes
// 0.0), while a decimal literal is the 0-1 scale (so 1.0 stays 1.0).
func TestNormalizeImportanceJSON(t *testing.T) {
	cases := []struct {
		raw  string
		want float64
		ok   bool
	}{
		{`1`, 0, true},
		{`2`, 0.25, true},
		{`3`, 0.5, true}, // save-to-memory sends exactly this
		{`5`, 1, true},
		{`0`, 0, true},
		{`0.5`, 0.5, true},
		{`1.0`, 1, true},
		{`0.8`, 0.8, true},
		{`6`, 0, false},
		{`-1`, 0, false},
		{`1.5`, 0, false},
		{`"high"`, 0, false},
	}
	for _, tc := range cases {
		got, err := NormalizeImportanceJSON(json.RawMessage(tc.raw))
		if tc.ok && err != nil {
			t.Errorf("NormalizeImportanceJSON(%s): unexpected error %v", tc.raw, err)
			continue
		}
		if !tc.ok && err == nil {
			t.Errorf("NormalizeImportanceJSON(%s) = %v, want an error", tc.raw, got)
			continue
		}
		if tc.ok && got != tc.want {
			t.Errorf("NormalizeImportanceJSON(%s) = %v, want %v", tc.raw, got, tc.want)
		}
	}
}

// C2: the review queue is proposals only — ordinary create/edit/
// archive events never appear in it.
func TestListEventsFilteredReviewQueue(t *testing.T) {
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	svc := NewService(database)
	ctx := context.Background()

	m := mustCreate(t, svc.Store, ctx, "fact", "Arief likes iced tea", 0.5)
	// Ordinary events: create (from mustCreate) + an edit.
	if _, _, err := svc.Store.Update(ctx, m.ID, Patch{Content: strPtr("Arief likes iced tea a lot")}, "user", "edited"); err != nil {
		t.Fatal(err)
	}
	// One real proposal from the extractor.
	if _, err := svc.ExtractProposals(ctx, "Tolong ingat bahwa saya suka teh melati panas"); err != nil {
		t.Fatal(err)
	}
	unreviewed := false
	events, err := svc.Store.ListEventsFiltered(ctx, ListEventsFilter{
		Actions: ProposalActions, Reviewed: &unreviewed, Limit: 50,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 1 {
		t.Fatalf("review queue = %d events, want exactly 1 proposal: %+v", len(events), events)
	}
	if events[0].Action != "propose_create" || events[0].Reviewed {
		t.Fatalf("review queue event = %+v, want one unreviewed propose_create", events[0])
	}
	// The full log still has everything (create + update + proposal).
	all, err := svc.Store.ListEvents(ctx, 50)
	if err != nil {
		t.Fatal(err)
	}
	if len(all) < 3 {
		t.Fatalf("full event log = %d, want at least 3", len(all))
	}
}

// C5/C12: facts that only appear in the ASSISTANT's reply become
// proposals — the user message here has no trigger words at all.
func TestExtractProposalsFromAssistantReply(t *testing.T) {
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	svc := NewService(database)
	ctx := context.Background()

	// Fake provider reply: the user only said "halo"; every fact
	// comes from the assistant's reply.
	n, err := svc.ExtractProposalsFromTurn(ctx, "halo",
		"Kamu tinggal di Kalideres, kan? Dan kamu suka teh melati panas.")
	if err != nil {
		t.Fatal(err)
	}
	if n < 1 {
		t.Fatalf("proposals = %d, want at least 1 from the assistant reply", n)
	}
	events, err := svc.Store.ListEvents(ctx, 50)
	if err != nil {
		t.Fatal(err)
	}
	foundHome, foundTea := false, false
	for _, ev := range events {
		if ev.Action != proposeCreateAction || ev.Reviewed {
			continue
		}
		if strings.Contains(ev.AfterText, "Kalideres") {
			foundHome = true
		}
		if strings.Contains(ev.AfterText, "teh melati") {
			foundTea = true
		}
	}
	if !foundHome || !foundTea {
		t.Fatalf("assistant-reply proposals missing home=%v tea=%v in %+v", foundHome, foundTea, events)
	}
	// Still proposal-only: nothing was created.
	if got, err := svc.Store.List(ctx, ListFilter{Status: "active", Limit: 10}); err != nil || len(got) != 0 {
		t.Fatalf("memories = %d, want 0 before review", len(got))
	}
}

// C5/C12: the LLM extraction path — a fake model reply with a fact
// that has NO trigger words anywhere proves the model path works;
// a failing model falls back to the rules honestly.
func TestExtractProposalsLLMPath(t *testing.T) {
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	svc := NewService(database)
	ctx := context.Background()

	// Fake "connected chat model": returns a JSON fact list for a
	// turn with no trigger words at all.
	svc.LLMExtract = func(ctx context.Context, userText, assistantText string) ([]Memory, error) {
		raw := `[{"kind":"preference","content":"Arief prefers working at night"}]`
		return ParseExtractedFacts(raw)
	}
	n, err := svc.ExtractProposalsFromTurn(ctx, "ok", "noted.")
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("proposals = %d, want 1 from the fake LLM reply", n)
	}
	events, err := svc.Store.ListEvents(ctx, 50)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, ev := range events {
		if ev.Action == proposeCreateAction && strings.Contains(ev.AfterText, "working at night") {
			found = true
		}
	}
	if !found {
		t.Fatalf("LLM proposal missing from %+v", events)
	}

	// Failing model: falls back to the rules (which find the
	// trigger-word fact in the user message).
	svc.LLMExtract = func(ctx context.Context, userText, assistantText string) ([]Memory, error) {
		return nil, errors.New("provider: quota exceeded")
	}
	n, err = svc.ExtractProposalsFromTurn(ctx, "Tolong ingat bahwa saya suka kopi tubruk", "")
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("fallback proposals = %d, want 1 from the rules", n)
	}
}

// ParseExtractedFacts drops empty/too-short items and defaults a
// bad kind to fact instead of failing the whole turn.
func TestParseExtractedFacts(t *testing.T) {
	raw := `Some chatter [{"kind":"bogus","content":"Arief lives in Kalideres, West Jakarta"},` +
		`{"kind":"preference","content":"x"},` +
		`{"kind":"preference","content":"Arief likes jasmine tea"}] trailing`
	got, err := ParseExtractedFacts(raw)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("facts = %+v, want 2 (short one dropped)", got)
	}
	if got[0].Kind != "fact" || !strings.Contains(got[0].Content, "Kalideres") {
		t.Fatalf("fact 0 = %+v, want kind fact about Kalideres", got[0])
	}
	if _, err := ParseExtractedFacts("no json here"); err == nil {
		t.Fatal("unparseable reply must error so the caller falls back to rules")
	}
}

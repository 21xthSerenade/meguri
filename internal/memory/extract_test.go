package memory

import (
	"context"
	"strings"
	"testing"

	"github.com/21xthSerenade/meguri/internal/db"
)

func TestExtractProposalsFromExplicitStatements(t *testing.T) {
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	svc := NewService(database)
	ctx := context.Background()

	n, err := svc.ExtractProposals(ctx, "Tolong ingat preferensi saya: saya suka teh melati panas.\nNama saya Arief.")
	if err != nil {
		t.Fatal(err)
	}
	if n != 2 {
		t.Fatalf("proposals = %d, want 2", n)
	}
	events, err := svc.Store.ListEvents(ctx, 50)
	if err != nil {
		t.Fatal(err)
	}
	proposals := 0
	for _, ev := range events {
		if ev.Action != proposeCreateAction {
			continue
		}
		proposals++
		if ev.Reviewed {
			t.Fatalf("proposal %d already reviewed", ev.ID)
		}
		if ev.Actor != "front" {
			t.Fatalf("proposal actor = %q, want front", ev.Actor)
		}
		if ev.AfterText == "" || ev.BeforeText == "" {
			t.Fatalf("proposal missing kind/content: %+v", ev)
		}
	}
	if proposals != 2 {
		t.Fatalf("proposal events = %d, want 2", proposals)
	}
	// Nothing was created: proposals are never applied silently.
	if got, err := svc.Store.List(ctx, ListFilter{Status: "active", Limit: 10}); err != nil || len(got) != 0 {
		t.Fatalf("memories = %d, want 0 before review", len(got))
	}
	// Approving one proposal through the review path creates it.
	var first MemoryEvent
	for _, ev := range events {
		if ev.Action == proposeCreateAction {
			first = ev
			break
		}
	}
	if err := svc.Keeper.ApplyProposal(ctx, first); err != nil {
		t.Fatalf("apply proposal: %v", err)
	}
	got, err := svc.Store.List(ctx, ListFilter{Status: "active", Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Content != first.AfterText {
		t.Fatalf("after apply, memories = %+v", got)
	}
}

func TestExtractProposalsSkipsDuplicatesAndDisabled(t *testing.T) {
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	svc := NewService(database)
	ctx := context.Background()

	mustCreate(t, svc.Store, ctx, "preference", "teh melati panas", 0.5)
	// Near-duplicate of the existing memory: no proposal.
	if n, err := svc.ExtractProposals(ctx, "Saya suka teh melati panas sekali."); err != nil || n != 0 {
		t.Fatalf("duplicate proposals = %d, err %v, want 0", n, err)
	}
	// Plain chat with no marker: no proposal.
	if n, err := svc.ExtractProposals(ctx, "Hari ini cuacanya cerah sekali."); err != nil || n != 0 {
		t.Fatalf("plain-chat proposals = %d, err %v, want 0", n, err)
	}
	// Too short a capture: no proposal.
	if n, err := svc.ExtractProposals(ctx, "Ingat ini."); err != nil || n != 0 {
		t.Fatalf("short proposals = %d, err %v, want 0", n, err)
	}
	// Memory disabled: nothing is proposed even for a marker.
	if err := svc.SaveSettings(ctx, Settings{Enabled: false, ContextBudgetTokens: 800, KeeperModel: "auto"}); err != nil {
		t.Fatal(err)
	}
	if n, err := svc.ExtractProposals(ctx, "Tolong ingat saya suka kopi hitam."); err != nil || n != 0 {
		t.Fatalf("disabled proposals = %d, err %v, want 0", n, err)
	}
}

func TestExtractCandidatesEnglish(t *testing.T) {
	got := extractCandidates("Please remember that I prefer working at night.\nMy name is Arief Rahman.")
	if len(got) != 2 {
		t.Fatalf("candidates = %+v, want 2", got)
	}
	if got[0].Kind != "fact" || !strings.Contains(got[0].Content, "prefer working at night") {
		t.Fatalf("candidate 0 = %+v", got[0])
	}
	if got[1].Kind != "person" || !strings.Contains(got[1].Content, "Arief Rahman") {
		t.Fatalf("candidate 1 = %+v", got[1])
	}
}

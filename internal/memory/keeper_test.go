package memory

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/21xthSerenade/meguri/internal/db"
)

func testKeeperStore(t *testing.T) (*Store, *Keeper, context.Context) {
	t.Helper()
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })
	s := NewStore(database)
	return s, NewKeeper(s), context.Background()
}

func TestKeeperDedupeMerge(t *testing.T) {
	s, k, ctx := testKeeperStore(t)
	// Near-duplicates: same tokens, different word order.
	a := mustCreate(t, s, ctx, "fact", "Arief likes iced tea with lemon and honey", 0.5)
	b := mustCreate(t, s, ctx, "fact", "Arief likes iced tea with honey and lemon", 0.9)
	_ = mustCreate(t, s, ctx, "fact", "The moon is made of cheese", 0.5)

	run, err := k.RunRules(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if run.Status != "ok" {
		t.Fatalf("run status = %q: %s", run.Status, run.Error)
	}
	// C3: the rules keeper proposes, it never applies. Nothing is
	// merged or superseded by the run itself; one proposal is made.
	if run.Merged != 0 || run.Superseded != 0 {
		t.Fatalf("merged=%d superseded=%d, want 0/0 (rules keeper is proposal-only)", run.Merged, run.Superseded)
	}
	if run.Proposals != 1 {
		t.Fatalf("proposals=%d, want 1", run.Proposals)
	}
	// Both memories are still active with their original content.
	for _, id := range []string{a.ID, b.ID} {
		got, err := s.Get(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		if got.Status != "active" {
			t.Fatalf("%s status = %q, want active (proposal must not apply itself)", id, got.Status)
		}
	}
	// Event log: one unreviewed propose_merge naming the survivor,
	// and NO merge/supersede event from the keeper.
	events, err := s.ListEvents(ctx, 50)
	if err != nil {
		t.Fatal(err)
	}
	proposalFound := false
	for _, ev := range events {
		if ev.Action == "merge" || ev.Action == "supersede" {
			t.Fatalf("keeper applied a %q event without approval: %+v", ev.Action, ev)
		}
		if ev.Action == "propose_merge" && ev.MemoryID == a.ID {
			if ev.Reviewed {
				t.Fatalf("proposal %d already reviewed", ev.ID)
			}
			if !strings.Contains(ev.Reason, b.ID) && !strings.Contains(ev.BeforeText, b.ID) {
				t.Fatalf("proposal does not name survivor %s: %+v", b.ID, ev)
			}
			proposalFound = true
		}
	}
	if !proposalFound {
		t.Fatalf("no propose_merge in events %+v", events)
	}
	// The run itself was recorded, with its proposal count.
	runs, err := s.ListKeeperRuns(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(runs) != 1 || runs[0].Proposals != 1 || runs[0].Mode != "rules" {
		t.Fatalf("keeper runs = %+v", runs)
	}
	// Approving the proposal applies the merge: the lower-importance
	// memory is superseded.
	events, err = s.ListEvents(ctx, 50)
	if err != nil {
		t.Fatal(err)
	}
	var proposal MemoryEvent
	for _, ev := range events {
		if ev.Action == "propose_merge" {
			proposal = ev
		}
	}
	if err := k.ApplyProposal(ctx, proposal); err != nil {
		t.Fatal(err)
	}
	gotA, err := s.Get(ctx, a.ID)
	if err != nil {
		t.Fatal(err)
	}
	if gotA.Status != "superseded" {
		t.Fatalf("loser status = %q, want superseded after approval", gotA.Status)
	}
	gotB, err := s.Get(ctx, b.ID)
	if err != nil {
		t.Fatal(err)
	}
	if gotB.Status != "active" {
		t.Fatalf("survivor status = %q, want active", gotB.Status)
	}
}

func TestKeeperDedupeKeepsDistinct(t *testing.T) {
	s, k, ctx := testKeeperStore(t)
	mustCreate(t, s, ctx, "fact", "Arief likes iced tea with lemon", 0.5)
	mustCreate(t, s, ctx, "fact", "Arief dislikes hot coffee in winter", 0.5)
	run, err := k.RunRules(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if run.Merged != 0 {
		t.Fatalf("merged = %d, want 0 for distinct memories", run.Merged)
	}
}

func TestKeeperLLMNeedsChatFunc(t *testing.T) {
	_, k, ctx := testKeeperStore(t)
	_, err := k.RunLLM(ctx, "auto")
	if err == nil || err.Error() != "llm keeper needs a connected account/model" {
		t.Fatalf("err = %v, want exact 'llm keeper needs a connected account/model'", err)
	}
}

func TestKeeperLLMProposalNotApplied(t *testing.T) {
	s, k, ctx := testKeeperStore(t)
	a := mustCreate(t, s, ctx, "fact", "Arief likes tea", 0.5)
	b := mustCreate(t, s, ctx, "fact", "Arief likes tea very much", 0.5)
	calls := 0
	k.ChatFunc = func(ctx context.Context, model, prompt string) (string, error) {
		calls++
		if !strings.Contains(prompt, a.ID) || !strings.Contains(prompt, b.ID) {
			t.Errorf("prompt missing memory ids")
		}
		proposals, _ := json.Marshal([]llmProposal{
			{Action: "merge", TargetID: a.ID, OtherID: b.ID, Reason: "duplicates"},
			{Action: "correct", TargetID: b.ID, CorrectedContent: "Arief likes iced tea very much", Reason: "more precise"},
		})
		return string(proposals), nil
	}
	run, err := k.RunLLM(ctx, "test-model")
	if err != nil {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Fatalf("chat calls = %d, want exactly 1 per run", calls)
	}
	if run.Proposals != 2 {
		t.Fatalf("proposals = %d, want 2", run.Proposals)
	}
	// NOT applied: both memories still active with original content.
	for _, id := range []string{a.ID, b.ID} {
		got, err := s.Get(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		if got.Status != "active" {
			t.Fatalf("%s status = %q, want active (proposal must not apply itself)", id, got.Status)
		}
	}
	if got, _ := s.Get(ctx, b.ID); got.Content != "Arief likes tea very much" {
		t.Fatalf("content changed without approval: %q", got.Content)
	}
	// Proposals sit in the event log, unreviewed.
	events, err := s.ListEvents(ctx, 50)
	if err != nil {
		t.Fatal(err)
	}
	proposals := 0
	for _, ev := range events {
		if strings.HasPrefix(ev.Action, "propose_") {
			proposals++
			if ev.Reviewed {
				t.Fatalf("proposal %d already reviewed", ev.ID)
			}
			if ev.Actor != "keeper" {
				t.Fatalf("proposal actor = %q, want keeper", ev.Actor)
			}
		}
	}
	if proposals != 2 {
		t.Fatalf("proposal events = %d, want 2", proposals)
	}
}

func TestKeeperApplyProposalMergeAndCorrect(t *testing.T) {
	s, k, ctx := testKeeperStore(t)
	a := mustCreate(t, s, ctx, "fact", "Arief likes tea", 0.5)
	b := mustCreate(t, s, ctx, "fact", "Arief likes tea very much", 0.9)
	k.ChatFunc = func(ctx context.Context, model, prompt string) (string, error) {
		proposals, _ := json.Marshal([]llmProposal{
			{Action: "merge", TargetID: a.ID, OtherID: b.ID, Reason: "duplicates"},
		})
		return string(proposals), nil
	}
	if _, err := k.RunLLM(ctx, "test-model"); err != nil {
		t.Fatal(err)
	}
	events, err := s.ListEvents(ctx, 50)
	if err != nil {
		t.Fatal(err)
	}
	var proposal MemoryEvent
	for _, ev := range events {
		if ev.Action == "propose_merge" {
			proposal = ev
		}
	}
	if proposal.ID == 0 {
		t.Fatal("no propose_merge event found")
	}
	// Applying merges a (lower importance) into b.
	if err := k.ApplyProposal(ctx, proposal); err != nil {
		t.Fatal(err)
	}
	gotA, _ := s.Get(ctx, a.ID)
	if gotA.Status != "superseded" {
		t.Fatalf("after apply, loser status = %q, want superseded", gotA.Status)
	}
	// A non-proposal event cannot be applied.
	events2, err := s.ListEvents(ctx, 50)
	if err != nil {
		t.Fatal(err)
	}
	var nonProposal MemoryEvent
	for _, ev := range events2 {
		if ev.Action == "create" {
			nonProposal = ev
			break
		}
	}
	if nonProposal.ID == 0 {
		t.Fatal("no create event found to test non-proposal apply")
	}
	if err := k.ApplyProposal(ctx, nonProposal); err == nil {
		t.Fatal("applying a non-proposal event should fail")
	}
}

func TestKeeperLLMBatchCap(t *testing.T) {
	s, k, ctx := testKeeperStore(t)
	for i := 0; i < 25; i++ {
		mustCreate(t, s, ctx, "fact", "distinct memory number alpha "+strings.Repeat("z", i+1), 0.5)
	}
	var sent int
	k.ChatFunc = func(ctx context.Context, model, prompt string) (string, error) {
		sent = strings.Count(prompt, "id=mem_")
		return "[]", nil
	}
	if _, err := k.RunLLM(ctx, "test-model"); err != nil {
		t.Fatal(err)
	}
	if sent != MaxLLMBatch {
		t.Fatalf("batch sent %d memories, want at most %d", sent, MaxLLMBatch)
	}
}

func TestKeeperLLMRotatesOnQuotaFailure(t *testing.T) {
	s, k, ctx := testKeeperStore(t)
	mustCreate(t, s, ctx, "fact", "Arief likes tea", 0.5)
	tried := []string{}
	k.ChatFunc = func(ctx context.Context, model, prompt string) (string, error) {
		tried = append(tried, model)
		if model == "test-model" {
			return "", errors.New("provider: quota exceeded for this account")
		}
		return "[]", nil
	}
	// Explicit rotation list: the failing model, then a healthy one.
	k.Candidates = func(ctx context.Context) ([]string, error) {
		return []string{"healthy-model", "third-model"}, nil
	}
	run, err := k.RunLLM(ctx, "test-model")
	if err != nil {
		t.Fatal(err)
	}
	if run.Status != "ok" {
		t.Fatalf("run status = %q: %s", run.Status, run.Error)
	}
	if run.Model != "healthy-model" {
		t.Fatalf("serving model = %q, want healthy-model", run.Model)
	}
	if run.Attempts != 2 {
		t.Fatalf("attempts = %d, want 2", run.Attempts)
	}
	if len(tried) != 2 || tried[0] != "test-model" || tried[1] != "healthy-model" {
		t.Fatalf("tried = %v, want [test-model healthy-model]", tried)
	}
	// The recorded run says which model served it.
	runs, err := s.ListKeeperRuns(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(runs) != 1 || runs[0].Model != "healthy-model" || runs[0].Attempts != 2 {
		t.Fatalf("recorded runs = %+v, want one run served by healthy-model in 2 attempts", runs)
	}
}

func TestKeeperLLMRotationStopsAtThreeAttempts(t *testing.T) {
	s, k, ctx := testKeeperStore(t)
	mustCreate(t, s, ctx, "fact", "Arief likes tea", 0.5)
	calls := 0
	k.ChatFunc = func(ctx context.Context, model, prompt string) (string, error) {
		calls++
		return "", errors.New("upstream: 429 rate limit exceeded")
	}
	k.Candidates = func(ctx context.Context) ([]string, error) {
		return []string{"m2", "m3", "m4", "m5"}, nil
	}
	run, err := k.RunLLM(ctx, "m1")
	if err == nil {
		t.Fatal("all models failing must fail the run")
	}
	if calls != MaxKeeperAttempts {
		t.Fatalf("chat calls = %d, want exactly %d", calls, MaxKeeperAttempts)
	}
	if run.Attempts != MaxKeeperAttempts {
		t.Fatalf("run attempts = %d, want %d", run.Attempts, MaxKeeperAttempts)
	}
	if run.Status != "failed" {
		t.Fatalf("run status = %q, want failed", run.Status)
	}
	if !strings.Contains(run.Error, "3 attempt") {
		t.Fatalf("run error = %q, want attempt count in it", run.Error)
	}
	_ = s
}

func TestKeeperLLMNonRetryableErrorFailsAtOnce(t *testing.T) {
	_, k, ctx := testKeeperStore(t)
	// No memories: RunLLM returns before any chat call. Add one so
	// the ChatFunc actually runs.
	s := k.Store
	mustCreate(t, s, ctx, "fact", "Arief likes tea", 0.5)
	calls := 0
	k.ChatFunc = func(ctx context.Context, model, prompt string) (string, error) {
		calls++
		return "", errors.New("bad request: prompt too long")
	}
	k.Candidates = func(ctx context.Context) ([]string, error) {
		return []string{"m2", "m3"}, nil
	}
	run, err := k.RunLLM(ctx, "m1")
	if err == nil {
		t.Fatal("non-retryable failure must fail the run")
	}
	if calls != 1 {
		t.Fatalf("chat calls = %d, want 1 (no rotation on bad request)", calls)
	}
	if run.Attempts != 1 {
		t.Fatalf("run attempts = %d, want 1", run.Attempts)
	}
}

func TestKeeperRulesArchiveIsProposal(t *testing.T) {
	s, k, ctx := testKeeperStore(t)
	// Stale: low importance, created long ago. CreatedAt is set at
	// insert time, so backdate it directly in SQLite.
	m := mustCreate(t, s, ctx, "fact", "Arief once tried a brand of tea in 2019", 0.1)
	old := time.Now().UTC().AddDate(0, 0, -120).Format(time.RFC3339)
	if _, err := s.DB().SQL().ExecContext(ctx,
		`UPDATE memories SET created_at = ?, updated_at = ? WHERE id = ?`, old, old, m.ID); err != nil {
		t.Fatal(err)
	}
	run, err := k.RunRules(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if run.Proposals != 1 {
		t.Fatalf("proposals = %d, want 1", run.Proposals)
	}
	if run.Archived != 0 {
		t.Fatalf("archived = %d, want 0 (rules keeper is proposal-only)", run.Archived)
	}
	// Still active: nothing was archived without approval.
	got, err := s.Get(ctx, m.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "active" {
		t.Fatalf("status = %q, want active before approval", got.Status)
	}
	// One unreviewed propose_archive event.
	events, err := s.ListEvents(ctx, 50)
	if err != nil {
		t.Fatal(err)
	}
	var proposal MemoryEvent
	for _, ev := range events {
		if ev.Action == "propose_archive" {
			proposal = ev
		}
		if ev.Action == "archive" {
			t.Fatalf("keeper archived without approval: %+v", ev)
		}
	}
	if proposal.ID == 0 {
		t.Fatalf("no propose_archive in %+v", events)
	}
	if proposal.Reviewed {
		t.Fatalf("proposal %d already reviewed", proposal.ID)
	}
	// Approving archives it (row stays, status archived).
	if err := k.ApplyProposal(ctx, proposal); err != nil {
		t.Fatal(err)
	}
	got, _ = s.Get(ctx, m.ID)
	if got.Status != "archived" {
		t.Fatalf("status = %q, want archived after approval", got.Status)
	}
}

func TestKeeperRunRecordsModelAttemptsAndArchived(t *testing.T) {
	s, k, ctx := testKeeperStore(t)
	mustCreate(t, s, ctx, "fact", "Arief likes tea", 0.5)
	tried := []string{}
	k.ChatFunc = func(ctx context.Context, model, prompt string) (string, error) {
		tried = append(tried, model)
		if model == "test-model" {
			return "", errors.New("provider: quota exceeded for this account")
		}
		return "[]", nil
	}
	k.Candidates = func(ctx context.Context) ([]string, error) {
		return []string{"healthy-model", "third-model"}, nil
	}
	run, err := k.RunLLM(ctx, "test-model")
	if err != nil {
		t.Fatal(err)
	}
	// The recorded run (not just the returned one) must carry the
	// serving model and the attempt count, so the UI/history can
	// show what actually happened (C14/B14).
	runs, err := s.ListKeeperRuns(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(runs) != 1 {
		t.Fatalf("runs = %d, want 1", len(runs))
	}
	rec := runs[0]
	if rec.Model != "healthy-model" {
		t.Fatalf("recorded model = %q, want healthy-model", rec.Model)
	}
	if rec.Attempts != 2 || run.Attempts != 2 {
		t.Fatalf("recorded attempts = %d (returned %d), want 2", rec.Attempts, run.Attempts)
	}
	if len(tried) != 2 || tried[1] != "healthy-model" {
		t.Fatalf("tried = %v, want rotation to healthy-model as 2nd attempt", tried)
	}
	// Archived counts survive the round-trip too (migration 0010):
	// a run recorded with Archived=3 reads back as 3.
	if err := s.RecordKeeperRun(ctx, KeeperRun{
		ID: "kr_testarch", Mode: "rules", Status: "ok",
		Archived: 3, Attempts: 1,
		StartedAt:  time.Now().UTC(),
		FinishedAt: time.Now().UTC(),
	}); err != nil {
		t.Fatal(err)
	}
	runs, err = s.ListKeeperRuns(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, r := range runs {
		if r.ID == "kr_testarch" {
			found = true
			if r.Archived != 3 {
				t.Fatalf("recorded archived = %d, want 3", r.Archived)
			}
		}
	}
	if !found {
		t.Fatalf("archived test run missing from %+v", runs)
	}
}

func TestKeeperDue(t *testing.T) {
	now := time.Now().UTC()
	if !KeeperDue(time.Time{}, "daily", now) {
		t.Fatal("never run must be due")
	}
	if !KeeperDue(now.Add(-25*time.Hour), "daily", now) {
		t.Fatal("last run 25h ago must be due on daily")
	}
	if KeeperDue(now.Add(-23*time.Hour), "daily", now) {
		t.Fatal("last run 23h ago must not be due on daily")
	}
	if KeeperDue(now.Add(-25*time.Hour), "weekly", now) {
		t.Fatal("last run 25h ago must not be due on weekly")
	}
	if !KeeperDue(now.Add(-8*24*time.Hour), "weekly", now) {
		t.Fatal("last run 8 days ago must be due on weekly")
	}
	if KeeperDue(now.Add(time.Hour), "daily", now) {
		t.Fatal("last run in the future must not be due")
	}
	if !KeeperDue(now.Add(-25*time.Hour), "bogus", now) {
		t.Fatal("unknown schedule must fall back to daily (25h due)")
	}
	if KeeperDue(now.Add(-23*time.Hour), "bogus", now) {
		t.Fatal("unknown schedule must fall back to daily (23h not due)")
	}
}

func TestSchedulerRunDueRespectsSchedule(t *testing.T) {
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	svc := NewService(database)
	ctx := context.Background()
	sch := NewScheduler(svc)
	mustCreate(t, svc.Store, ctx, "fact", "Arief likes tea", 0.5)
	// First run: due (never run), runs the rules keeper.
	ran, err := sch.RunDue(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !ran {
		t.Fatal("first RunDue must run")
	}
	// Second run right after: not due, nothing happens.
	ran, err = sch.RunDue(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if ran {
		t.Fatal("second RunDue must not run within the interval")
	}
	// Weekly schedule with a run just now: still not due.
	st, _ := svc.Settings(ctx)
	st.KeeperSchedule = "weekly"
	if err := svc.SaveSettings(ctx, st); err != nil {
		t.Fatal(err)
	}
	ran, err = sch.RunDue(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if ran {
		t.Fatal("RunDue must not run on weekly right after a run")
	}
}

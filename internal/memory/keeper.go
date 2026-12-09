package memory

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// DedupeJaccard is the token-Jaccard threshold at which two active
// memories count as near-duplicates.
const DedupeJaccard = 0.85

// StaleAfterDays is the age after which a low-importance, never
// (recently) accessed memory is archived by the rules keeper.
const StaleAfterDays = 90

// StaleImportanceBelow archives only memories below this importance.
const StaleImportanceBelow = 0.3

// MaxLLMBatch is the most active memories one LLM keeper run sends
// in a single call.
const MaxLLMBatch = 20

// MaxKeeperAttempts caps one LLM keeper run at 3 model attempts:
// the requested model, then the next healthy models from the
// router's rotation (see Candidates). A run that fails on every
// attempt is recorded as failed with the attempt count.
const MaxKeeperAttempts = 3

// ChatFunc is the keeper's one LLM call per run: model and a prompt
// in, the model's raw reply out. It is nil when no account/model is
// connected, and RunLLM then fails honestly instead of faking a pass.
type ChatFunc func(ctx context.Context, model, prompt string) (string, error)

// Keeper is the back/keeper AI: it tidies shared memory async and
// periodically, never per message. NOTHING the keeper finds is
// applied by itself: rules mode and LLM mode alike only ever write
// proposals (reviewed=0) — dedupe becomes propose_merge, stale
// becomes propose_archive — and the user applies or rejects them in
// Settings > Memori. That is what the mockup promises ("Keeper tidak
// mengubah apa pun sebelum Anda menyetujui") and what the UI claims
// ("It never changes anything before you approve it"). Every
// proposal is logged; approvals are applied by ApplyProposal.
type Keeper struct {
	Store *Store
	// ChatFunc, when set, serves LLM mode. Nil means LLM mode is
	// unavailable.
	ChatFunc ChatFunc
	// Candidates, when set, returns the ordered models to try after
	// the requested one fails (the router's rotation: healthy
	// accounts/models first). Nil means the router aliases
	// auto/fast/smart, which resolve through the same rotation.
	Candidates func(ctx context.Context) ([]string, error)
}

// NewKeeper builds a Keeper over store.
func NewKeeper(store *Store) *Keeper { return &Keeper{Store: store} }

// RunRules runs the deterministic keeper: dedupe near-duplicates,
// then propose archiving stale low-importance memories. It records
// a keeper run and returns it. Nothing is applied: every finding is
// a proposal (reviewed=0) for the user to approve, and
// run.Merged/Superseded/Archived stay 0 — they only count what was
// actually applied, which for a rules run is nothing. It never
// hard-deletes anything.
func (k *Keeper) RunRules(ctx context.Context) (KeeperRun, error) {
	started := time.Now().UTC()
	run := KeeperRun{ID: newID("kr_"), Mode: "rules", Status: "ok", StartedAt: started}
	proposals, err := k.dedupe(ctx)
	if err != nil {
		return k.finishRun(ctx, run, err)
	}
	run.Proposals += proposals
	archived, err := k.archiveStale(ctx)
	if err != nil {
		return k.finishRun(ctx, run, err)
	}
	run.Proposals += archived
	return k.finishRun(ctx, run, nil)
}

// dedupe proposes merging near-duplicate active memories pairwise.
// The survivor is the higher-importance one (newer on a tie); the
// proposal names the loser (MemoryID) and the survivor
// (BeforeText). Nothing is superseded here: the user approves the
// propose_merge event, and only then does ApplyProposal supersede
// the loser.
func (k *Keeper) dedupe(ctx context.Context) (proposals int, err error) {
	active, err := k.Store.List(ctx, ListFilter{Status: "active", Limit: 200})
	if err != nil {
		return 0, err
	}
	dead := make(map[string]bool)
	for i := 0; i < len(active); i++ {
		if dead[active[i].ID] {
			continue
		}
		for j := i + 1; j < len(active); j++ {
			if dead[active[j].ID] {
				continue
			}
			sim := jaccard(active[i].Content, active[j].Content)
			if sim < DedupeJaccard {
				continue
			}
			survivor, loser := pickSurvivor(active[i], active[j])
			if _, err := k.Store.LogEvent(ctx, MemoryEvent{
				MemoryID: loser.ID, Action: "propose_merge", Actor: "keeper",
				BeforeText: survivor.ID, AfterText: loser.Content,
				Reason:   fmt.Sprintf("possible duplicate of %s (token Jaccard %.2f) — needs your approval", survivor.ID, sim),
				Reviewed: false,
			}); err != nil {
				return proposals, err
			}
			dead[loser.ID] = true
			proposals++
		}
	}
	return proposals, nil
}

// pickSurvivor returns (survivor, loser): higher importance wins,
// newer updated_at breaks ties.
func pickSurvivor(a, b Memory) (Memory, Memory) {
	if a.Importance != b.Importance {
		if a.Importance > b.Importance {
			return a, b
		}
		return b, a
	}
	if a.UpdatedAt.After(b.UpdatedAt) {
		return a, b
	}
	return b, a
}

// archiveStale proposes archiving active memories older than
// StaleAfterDays with importance below StaleImportanceBelow that
// were never accessed (or not accessed in that long). Nothing is
// archived here: each candidate becomes a propose_archive event
// (reviewed=0) and only an approved one is archived by
// ApplyProposal. It never deletes.
func (k *Keeper) archiveStale(ctx context.Context) (int, error) {
	active, err := k.Store.List(ctx, ListFilter{Status: "active", Limit: 200})
	if err != nil {
		return 0, err
	}
	cutoff := time.Now().AddDate(0, 0, -StaleAfterDays)
	proposals := 0
	for _, m := range active {
		if m.Importance >= StaleImportanceBelow {
			continue
		}
		if m.CreatedAt.After(cutoff) {
			continue
		}
		if !m.LastAccessed.IsZero() && m.LastAccessed.After(cutoff) {
			continue
		}
		if _, err := k.Store.LogEvent(ctx, MemoryEvent{
			MemoryID: m.ID, Action: "propose_archive", Actor: "keeper",
			BeforeText: m.Content,
			Reason:     fmt.Sprintf("stale: older than %d days, importance %.2f, not accessed recently — needs your approval", StaleAfterDays, m.Importance),
			Reviewed:   false,
		}); err != nil {
			return proposals, fmt.Errorf("memory: keeper propose archive %q: %w", m.ID, err)
		}
		proposals++
	}
	return proposals, nil
}

// llmProposal is one proposal parsed from the keeper LLM's JSON.
type llmProposal struct {
	Action           string `json:"action"`
	TargetID         string `json:"target_id"`
	OtherID          string `json:"other_id"`
	CorrectedContent string `json:"corrected_content"`
	Reason           string `json:"reason"`
}

// RunLLM runs the LLM keeper once: one ChatFunc call over a batch of
// at most MaxLLMBatch active memories, asking for JSON proposals
// only. Every proposal is stored as a memory_events row with
// reviewed=0 and is NOT applied. Without a ChatFunc it returns the
// honest error "llm keeper needs a connected account/model".
//
// Rotation: when the ChatFunc call fails with a quota/auth/rate-limit
// or upstream-unavailable error, the run retries with the next model
// from the rotation (Candidates, or the router aliases auto/fast/
// smart), up to MaxKeeperAttempts attempts in total. run.Model is
// the model that actually served the run; run.Attempts counts the
// tries. A failure that is not retryable (e.g. a bad request) fails
// the run at once instead of burning attempts on other models.
func (k *Keeper) RunLLM(ctx context.Context, model string) (KeeperRun, error) {
	started := time.Now().UTC()
	if model == "" {
		model = "auto"
	}
	run := KeeperRun{ID: newID("kr_"), Mode: "llm", Model: model, Status: "ok", StartedAt: started}
	if k.ChatFunc == nil {
		run.Attempts = 1
		return k.finishRun(ctx, run, errors.New("llm keeper needs a connected account/model"))
	}
	active, err := k.Store.List(ctx, ListFilter{Status: "active", Limit: MaxLLMBatch})
	if err != nil {
		return k.finishRun(ctx, run, err)
	}
	if len(active) == 0 {
		return k.finishRun(ctx, run, nil)
	}
	prompt := llmKeeperPrompt(active)
	attemptModels := k.attemptModels(ctx, model)
	var raw string
	var lastErr error
	for i, attempt := range attemptModels {
		raw, lastErr = k.ChatFunc(ctx, attempt, prompt)
		run.Attempts = i + 1
		if lastErr == nil {
			run.Model = attempt
			break
		}
		if !isRetryableKeeperErr(lastErr) {
			break
		}
	}
	if lastErr != nil {
		return k.finishRun(ctx, run, fmt.Errorf("memory: llm keeper chat failed after %d attempt(s): %w", run.Attempts, lastErr))
	}
	proposals, err := parseLLMProposals(raw)
	if err != nil {
		return k.finishRun(ctx, run, fmt.Errorf("memory: llm keeper returned unparseable proposals: %w", err))
	}
	byID := make(map[string]Memory, len(active))
	for _, m := range active {
		byID[m.ID] = m
	}
	for _, p := range proposals {
		target, ok := byID[p.TargetID]
		if !ok {
			continue
		}
		switch p.Action {
		case "merge", "supersede":
			other, ok := byID[p.OtherID]
			if !ok || other.ID == target.ID {
				continue
			}
			action := "propose_merge"
			if p.Action == "supersede" {
				// No propose_supersede event exists; supersede
				// proposals ride as propose_correct with the
				// other id in before_text and no corrected
				// content, so ApplyProposal can tell them apart
				// from content corrections.
				action = "propose_correct"
			}
			if _, err := k.Store.LogEvent(ctx, MemoryEvent{
				MemoryID: target.ID, Action: action, Actor: "keeper",
				BeforeText: other.ID, AfterText: "",
				Reason: p.Reason, Reviewed: false,
			}); err != nil {
				return k.finishRun(ctx, run, err)
			}
			run.Proposals++
		case "correct":
			if strings.TrimSpace(p.CorrectedContent) == "" {
				continue
			}
			if _, err := k.Store.LogEvent(ctx, MemoryEvent{
				MemoryID: target.ID, Action: "propose_correct", Actor: "keeper",
				BeforeText: target.Content, AfterText: p.CorrectedContent,
				Reason: p.Reason, Reviewed: false,
			}); err != nil {
				return k.finishRun(ctx, run, err)
			}
			run.Proposals++
		default:
			continue
		}
	}
	return k.finishRun(ctx, run, nil)
}

// attemptModels is the ordered model list one LLM keeper run tries:
// the requested model first, then the rotation (Candidates, or the
// router aliases), deduplicated, capped at MaxKeeperAttempts.
func (k *Keeper) attemptModels(ctx context.Context, model string) []string {
	out := []string{model}
	seen := map[string]bool{model: true}
	var next []string
	if k.Candidates != nil {
		if cand, err := k.Candidates(ctx); err == nil {
			next = cand
		}
	} else {
		next = []string{"auto", "fast", "smart"}
	}
	for _, m := range next {
		m = strings.TrimSpace(m)
		if m == "" || seen[m] {
			continue
		}
		seen[m] = true
		out = append(out, m)
		if len(out) >= MaxKeeperAttempts {
			break
		}
	}
	return out
}

// isRetryableKeeperErr reports whether a keeper chat failure is
// worth retrying on another model: quota/auth/rate-limit and
// upstream-unavailable failures. Anything else (bad request, bad
// prompt, unparseable reply) fails the run at once.
func isRetryableKeeperErr(err error) bool {
	if err == nil {
		return false
	}
	s := strings.ToLower(err.Error())
	for _, sub := range []string{
		"quota", "rate limit", "rate_limit", "429", "too many requests",
		"401", "403", "unauthorized", "forbidden", "invalid api key",
		"authentication", "exhausted", "insufficient", "out of credits",
		"overloaded", "503", "502", "unavailable", "timeout", "timed out",
		"no account can serve", "no candidate",
	} {
		if strings.Contains(s, sub) {
			return true
		}
	}
	return false
}

// llmKeeperPrompt asks for JSON proposals only, over the batch.
func llmKeeperPrompt(memories []Memory) string {
	var b strings.Builder
	b.WriteString("You are the keeper for a personal memory store. " +
		"Review these active memories and propose only real fixes: merge exact or near-duplicates, " +
		"supersede a memory that an older one contradicts or replaces, or correct a clear factual error. " +
		"Do not invent memories. Reply with a JSON array only, no other text. " +
		"Each item: {\"action\":\"merge\"|\"supersede\"|\"correct\", \"target_id\":\"...\", " +
		"\"other_id\":\"...\" (for merge/supersede), \"corrected_content\":\"...\" (for correct), " +
		"\"reason\":\"...\"}. An empty array [] means nothing to fix.\n\nMemories:\n")
	for _, m := range memories {
		fmt.Fprintf(&b, "- id=%s kind=%s importance=%.2f content=%s\n", m.ID, m.Kind, m.Importance, m.Content)
	}
	return b.String()
}

// parseLLMProposals extracts the first JSON array from the reply.
func parseLLMProposals(raw string) ([]llmProposal, error) {
	start := strings.Index(raw, "[")
	end := strings.LastIndex(raw, "]")
	if start < 0 || end < 0 || end <= start {
		return nil, errors.New("no JSON array in reply")
	}
	var out []llmProposal
	if err := json.Unmarshal([]byte(raw[start:end+1]), &out); err != nil {
		return nil, err
	}
	if out == nil {
		out = []llmProposal{}
	}
	return out, nil
}

// ApplyProposal applies one pending (reviewed=0) LLM proposal event.
// The caller marks the proposal reviewed afterwards and logs the
// approve event. It returns an error for non-proposal events.
//
// Proposal encoding (see RunLLM / RunRules): propose_merge has the survivor id
// in BeforeText; propose_correct with AfterText set is a content
// correction (BeforeText holds the old content); propose_correct
// with BeforeText holding another memory id and empty AfterText is
// a supersede proposal; propose_archive archives the memory in
// MemoryID (BeforeText holds its content for review).
func (k *Keeper) ApplyProposal(ctx context.Context, ev MemoryEvent) error {
	if ev.Reviewed {
		return errors.New("memory: proposal already reviewed")
	}
	switch ev.Action {
	case proposeCreateAction:
		return k.applyProposeCreate(ctx, ev)
	case "propose_merge":
		target, err := k.Store.Get(ctx, ev.MemoryID)
		if err != nil {
			return err
		}
		other, err := k.Store.Get(ctx, ev.BeforeText)
		if err != nil {
			return fmt.Errorf("memory: merge survivor %q not found: %w", ev.BeforeText, err)
		}
		survivor, loser := pickSurvivor(target, other)
		if _, err := k.Store.Supersede(ctx, loser.ID, "user",
			fmt.Sprintf("approved merge into %s: %s", survivor.ID, ev.Reason)); err != nil {
			return err
		}
		_, _ = k.Store.LogEvent(ctx, MemoryEvent{
			MemoryID: loser.ID, Action: "merge", Actor: "user",
			BeforeText: loser.Content, AfterText: survivor.Content,
			Reason: fmt.Sprintf("approved proposal %d: %s", ev.ID, ev.Reason), Reviewed: true,
		})
		return nil
	case "propose_correct":
		if ev.AfterText != "" {
			// Content correction.
			_, _, err := k.Store.Update(ctx, ev.MemoryID,
				Patch{Content: &ev.AfterText}, "user",
				fmt.Sprintf("approved correction (proposal %d): %s", ev.ID, ev.Reason))
			return err
		}
		// Supersede proposal: BeforeText is the replacing memory.
		if _, err := k.Store.Get(ctx, ev.BeforeText); err != nil {
			return fmt.Errorf("memory: supersede replacement %q not found: %w", ev.BeforeText, err)
		}
		_, err := k.Store.Supersede(ctx, ev.MemoryID, "user",
			fmt.Sprintf("approved supersede in favour of %s (proposal %d): %s", ev.BeforeText, ev.ID, ev.Reason))
		return err
	case "propose_archive":
		// Stale proposal from the rules keeper: archive the memory.
		_, err := k.Store.Archive(ctx, ev.MemoryID, "user",
			fmt.Sprintf("approved archive (proposal %d): %s", ev.ID, ev.Reason))
		return err
	default:
		return fmt.Errorf("memory: event %d (%s) is not a proposal", ev.ID, ev.Action)
	}
}

// finishRun stamps the run finished, records it, and returns it with
// the error (if any) attached as status=failed. A run that never set
// an attempt count (rules mode) counts as one attempt.
func (k *Keeper) finishRun(ctx context.Context, run KeeperRun, err error) (KeeperRun, error) {
	run.FinishedAt = time.Now().UTC()
	if run.Attempts <= 0 {
		run.Attempts = 1
	}
	if err != nil {
		run.Status = "failed"
		run.Error = err.Error()
	}
	if recErr := k.Store.RecordKeeperRun(ctx, run); recErr != nil {
		if err != nil {
			return run, fmt.Errorf("memory: keeper run failed (%v) and recording it failed: %w", err, recErr)
		}
		return run, recErr
	}
	return run, err
}

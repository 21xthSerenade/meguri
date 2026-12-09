package memory

import (
	"context"
	"fmt"
	"regexp"
	"strings"
)

// Front-AI auto-write (Gap 6): a rules-based extractor that runs
// after a chat response, only when memory is enabled. It finds
// candidate facts in the user's own message — explicit "remember
// this" style statements, preferences, and stable entities (name,
// home, work) — and stores each as a memory_events proposal
// (reviewed=0). NOTHING is ever applied silently: the user approves
// or rejects each proposal in Settings > Memori, through the same
// review flow as LLM keeper proposals (ApplyProposal, action
// "propose_create"). The extractor is rules, not an LLM call, so it
// runs with no account and no tokens.
//
// Proposal encoding: Action "propose_create", MemoryID empty (the
// memory does not exist yet), BeforeText holds the kind, AfterText
// holds the proposed content, Actor "front".

// MaxProposalsPerMessage caps how many proposals one chat message
// can produce, so a long message cannot spam the review queue.
const MaxProposalsPerMessage = 3

// extractRule is one marker pattern: an explicit statement shape and
// the memory kind its captures become.
type extractRule struct {
	re   *regexp.Regexp
	kind string
}

func mustRule(pattern, kind string) extractRule {
	// Anchored to the start of the line: a mid-sentence "ingat" is
	// not an instruction to remember something.
	return extractRule{re: regexp.MustCompile(`^\s*` + pattern), kind: kind}
}

// extractRules runs in order; the first rule that matches a line
// wins it. (?i) covers ID + EN in one pattern where the wording
// overlaps; separate rules keep the ID markers ("ingat", "saya suka")
// from colliding with English ones.
var extractRules = []extractRule{
	// Explicit "remember this" (ID + EN).
	mustRule(`(?i)(?:tolong\s+)?ingat(?:lah|kan)?\s*(?:bahwa|that)?\s*(.+)`, "fact"),
	mustRule(`(?i)(?:please\s+)?remember\s*(?:that)?\s*(.+)`, "fact"),
	// Preferences (ID + EN).
	mustRule(`(?i)preferensi\s+(?:saya|aku|gue)\s*(?:adalah|:)?\s*(.+)`, "preference"),
	mustRule(`(?i)(?:saya|aku|gue)\s+lebih\s+suka\s+(.+)`, "preference"),
	mustRule(`(?i)(?:saya|aku|gue)\s+(?:suka|senang|tidak\s+suka|nggak\s+suka|gak\s+suka)\s+(.+)`, "preference"),
	mustRule(`(?i)my\s+preference\s*(?:is|:)?\s*(.+)`, "preference"),
	mustRule(`(?i)i\s+(?:prefer|like|love|don't\s+like|do\s+not\s+like)\s+(.+)`, "preference"),
	// Name (ID + EN). The whole statement is the proposal ("Nama
	// saya Arief"), not the bare name ("Arief" alone says nothing).
	mustRule(`(?i)(nama\s+(?:saya|aku|gue)\s*(?:adalah|:)?\s*.+)`, "person"),
	mustRule(`(?i)(my\s+name\s+is\s+.+)`, "person"),
	// Stable entities: home / work (ID + EN).
	mustRule(`(?i)(?:saya|aku|gue)\s+tinggal\s+di\s+(.+)`, "fact"),
	mustRule(`(?i)(?:saya|aku|gue)\s+(?:kerja|bekerja)\s+(?:di|sebagai)\s+(.+)`, "fact"),
	mustRule(`(?i)i\s+live\s+in\s+(.+)`, "fact"),
	mustRule(`(?i)i\s+work\s+(?:at|as|for)\s+(.+)`, "fact"),
}

// extractCandidates pulls (kind, content) pairs out of one user
// message, line by line. A capture must be at least 8 runes with at
// least two words — "ingat ini" is not a fact worth reviewing. The
// proposed content keeps the user's own wording, trimmed and
// sentence-capped at MaxContentChars.
func extractCandidates(text string) []Memory {
	var out []Memory
	seen := map[string]bool{}
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		for _, rule := range extractRules {
			m := rule.re.FindStringSubmatch(line)
			if m == nil {
				continue
			}
			content := cleanExtracted(m[1])
			if content == "" {
				break
			}
			key := rule.kind + "\x00" + strings.ToLower(content)
			if seen[key] {
				break
			}
			seen[key] = true
			out = append(out, Memory{Kind: rule.kind, Content: content, Source: "front"})
			if len(out) >= MaxProposalsPerMessage {
				return out
			}
			break // one rule per line
		}
	}
	return out
}

// cleanExtracted normalises one capture: trailing punctuation the
// user typed as sentence end (".", "!") is dropped, quotes are
// stripped, and over-long captures are cut at MaxContentChars.
func cleanExtracted(s string) string {
	s = strings.TrimSpace(s)
	s = strings.Trim(s, `"'`)
	s = strings.TrimRight(s, ".!")
	s = strings.TrimSpace(s)
	if len([]rune(s)) < 8 {
		return ""
	}
	if len(strings.Fields(s)) < 2 {
		return ""
	}
	if len([]rune(s)) > MaxContentChars {
		s = string([]rune(s)[:MaxContentChars])
	}
	return s
}

// ExtractProposals runs the extractor over one user message and
// stores each new candidate as an unreviewed propose_create event.
// It returns how many proposals were stored. When memory is
// disabled it stores nothing and returns 0. A candidate that is a
// near-duplicate (token Jaccard >= DedupeJaccard) of an existing
// active memory, or of an earlier proposal from this same message,
// is skipped, so the review queue does not fill with repeats.
func (s *Service) ExtractProposals(ctx context.Context, userText string) (int, error) {
	st, err := s.Settings(ctx)
	if err != nil {
		return 0, err
	}
	if !st.Enabled {
		return 0, nil
	}
	candidates := extractCandidates(userText)
	if len(candidates) == 0 {
		return 0, nil
	}
	active, err := s.Store.List(ctx, ListFilter{Status: "active", Limit: 200})
	if err != nil {
		return 0, err
	}
	stored := 0
	for _, c := range candidates {
		dup := false
		for _, m := range active {
			// Near-duplicate (same Jaccard rule as the keeper) or
			// covered: every token of the shorter text already sits
			// inside the longer one ("teh melati panas" is already
			// remembered when "teh melati panas sekali" arrives).
			if jaccard(c.Content, m.Content) >= DedupeJaccard || memoryCovers(c.Content, m.Content) {
				dup = true
				break
			}
		}
		if dup {
			continue
		}
		if _, err := s.Store.LogEvent(ctx, MemoryEvent{
			MemoryID: "", Action: "propose_create", Actor: "front",
			BeforeText: c.Kind, AfterText: c.Content,
			Reason:   "front AI auto-write from chat — needs your approval in Settings > Memori",
			Reviewed: false,
		}); err != nil {
			return stored, err
		}
		stored++
	}
	return stored, nil
}

// memoryCovers reports whether the shorter of a/b has all of its
// tokens inside the longer one (at least 2 tokens): the fact is
// already remembered, only worded a little wider or narrower.
func memoryCovers(a, b string) bool {
	ta := tokenSet(a)
	tb := tokenSet(b)
	if len(ta) < 2 || len(tb) < 2 {
		return false
	}
	short, long := ta, tb
	if len(ta) > len(tb) {
		short, long = tb, ta
	}
	for tok := range short {
		if !long[tok] {
			return false
		}
	}
	return true
}

// proposeCreateAction is the event action the extractor writes.
const proposeCreateAction = "propose_create"

// applyProposeCreate creates the memory a propose_create event
// proposes. It is called only from the review flow (user approved),
// never by the extractor itself.
func (k *Keeper) applyProposeCreate(ctx context.Context, ev MemoryEvent) error {
	kind := strings.TrimSpace(ev.BeforeText)
	if !validKind(kind) {
		kind = "fact"
	}
	content := strings.TrimSpace(ev.AfterText)
	if content == "" {
		return fmt.Errorf("memory: proposal %d has no content", ev.ID)
	}
	_, err := k.Store.Create(ctx, Memory{
		Kind: kind, Content: content, Source: "front",
		SourceDetail: "auto-write from chat",
		Importance:   0.5,
	})
	return err
}

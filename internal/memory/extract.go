package memory

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
)

// Front-AI auto-write (Gap 6, fixed C5): a rules-based extractor
// that runs after a chat response, only when memory is enabled. It
// finds candidate facts in BOTH turns of the exchange — the user's
// message (explicit "remember this" statements, preferences, stable
// entities) AND the assistant's reply (facts about the user the
// reply states or confirms, e.g. "Kamu tinggal di Kalideres") —
// and stores each as a memory_events proposal (reviewed=0). NOTHING
// is ever applied silently: the user approves or rejects each
// proposal in Settings > Memori, through the same review flow as
// LLM keeper proposals (ApplyProposal, action "propose_create").
//
// LLM extraction: when the server wires Service.LLMExtract (serve3
// does, using the connected chat model), the extractor asks that
// model for durable facts from the turn first, and only falls back
// to the rules below when the model is unavailable or returns
// nothing. Honest limits: the LLM path costs one extra model call
// per chat turn (on top of the reply itself), it only runs when an
// account is connected (otherwise the rules run alone), and its
// proposals are still proposals — reviewed=0, never auto-applied.
// The rules below are the fallback, not a claim of LLM behaviour.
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

// assistantRules match facts about the user stated in the
// ASSISTANT's reply: "Kamu tinggal di Kalideres", "Kamu suka teh
// melati", "Nama kamu Arief". They run over the reply only — a
// second-person statement in the user's own message ("kamu ...")
// would be about someone else. The user rules also run over the
// reply (an assistant saying "Saya ingat kamu suka teh melati"
// matches the "ingat" rule), so confirmations are caught too.
// The proposed content keeps the reply's wording about the user;
// the kind is what the statement is.
var assistantRules = []extractRule{
	mustRule(`(?i)(?:kamu|anda)\s+tinggal\s+di\s+(.+)`, "fact"),
	mustRule(`(?i)(?:kamu|anda)\s+(?:suka|senang|tidak\s+suka|nggak\s+suka|gak\s+suka)\s+(.+)`, "preference"),
	mustRule(`(?i)nama\s+(?:kamu|anda)\s+(?:adalah|:)?\s*(.+)`, "person"),
	mustRule(`(?i)(?:kamu|anda)\s+(?:kerja|bekerja)\s+(?:di|sebagai)\s+(.+)`, "fact"),
	mustRule(`(?i)you\s+live\s+in\s+(.+)`, "fact"),
	mustRule(`(?i)you\s+(?:like|love|prefer|don't\s+like|do\s+not\s+like)\s+(.+)`, "preference"),
	mustRule(`(?i)your\s+name\s+is\s+(.+)`, "person"),
}

// extractCandidatesFromAssistant pulls (kind, content) pairs out of
// one assistant reply, line by line, with the assistant rules first
// and the user rules as a second pass (for "Saya ingat ..." style
// confirmations). One rule per line; capped at MaxProposalsPerMessage.
func extractCandidatesFromAssistant(text string) []Memory {
	var out []Memory
	seen := map[string]bool{}
	add := func(kind, content string) {
		content = cleanExtracted(content)
		if content == "" {
			return
		}
		key := kind + "\x00" + strings.ToLower(content)
		if seen[key] {
			return
		}
		seen[key] = true
		out = append(out, Memory{Kind: kind, Content: content, Source: "front"})
	}
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || len(out) >= MaxProposalsPerMessage {
			continue
		}
		matched := false
		for _, rule := range assistantRules {
			if m := rule.re.FindStringSubmatch(line); m != nil {
				add(rule.kind, m[1])
				matched = true
				break
			}
		}
		if matched {
			continue
		}
		for _, rule := range extractRules {
			if m := rule.re.FindStringSubmatch(line); m != nil {
				add(rule.kind, m[1])
				break
			}
		}
	}
	return out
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
// Kept for callers that only have the user turn; prefer
// ExtractProposalsFromTurn when the assistant reply is available.
func (s *Service) ExtractProposals(ctx context.Context, userText string) (int, error) {
	return s.ExtractProposalsFromTurn(ctx, userText, "")
}

// ExtractProposalsFromTurn runs the extractor over one full chat
// turn — the user's message AND the assistant's reply — and stores
// each new candidate as an unreviewed propose_create event. It
// returns how many proposals were stored. When memory is disabled
// it stores nothing and returns 0. A candidate that is a
// near-duplicate (token Jaccard >= DedupeJaccard) of an existing
// active memory, or of an earlier proposal from this same turn, is
// skipped, so the review queue does not fill with repeats.
//
// Candidate source: when Service.LLMExtract is set (serve3 wires it
// to the connected chat model), the model is asked for durable facts
// from the turn first; its non-empty answer replaces the rules.
// When it is unset, errors, or returns nothing, the rules below run
// instead — so extraction still works with no account and no tokens.
func (s *Service) ExtractProposalsFromTurn(ctx context.Context, userText, assistantText string) (int, error) {
	st, err := s.Settings(ctx)
	if err != nil {
		return 0, err
	}
	if !st.Enabled {
		return 0, nil
	}
	candidates := s.extractTurnCandidates(ctx, userText, assistantText)
	if len(candidates) == 0 {
		return 0, nil
	}
	return s.storeProposals(ctx, candidates)
}

// extractTurnCandidates picks the candidate list for one turn: the
// LLM's facts when wired and productive, otherwise the rules over
// both turns.
func (s *Service) extractTurnCandidates(ctx context.Context, userText, assistantText string) []Memory {
	if s.LLMExtract != nil {
		if got, err := s.LLMExtract(ctx, userText, assistantText); err == nil && len(got) > 0 {
			out := make([]Memory, 0, len(got))
			for _, c := range got {
				if strings.TrimSpace(c.Content) == "" {
					continue
				}
				if !validKind(c.Kind) {
					c.Kind = "fact"
				}
				c.Source = "front"
				out = append(out, c)
				if len(out) >= MaxProposalsPerMessage {
					break
				}
			}
			if len(out) > 0 {
				return out
			}
		}
	}
	candidates := extractCandidates(userText)
	if strings.TrimSpace(assistantText) != "" {
		candidates = append(candidates, extractCandidatesFromAssistant(assistantText)...)
	}
	if len(candidates) > MaxProposalsPerMessage {
		candidates = candidates[:MaxProposalsPerMessage]
	}
	return candidates
}

// storeProposals stores each candidate as an unreviewed
// propose_create event, skipping near-duplicates of active memories
// and of earlier proposals from the same turn.
func (s *Service) storeProposals(ctx context.Context, candidates []Memory) (int, error) {
	active, err := s.Store.List(ctx, ListFilter{Status: "active", Limit: 200})
	if err != nil {
		return 0, err
	}
	stored := 0
	seen := map[string]bool{}
	for _, c := range candidates {
		key := c.Kind + "\x00" + strings.ToLower(strings.TrimSpace(c.Content))
		if seen[key] {
			continue
		}
		seen[key] = true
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

// LLMExtractPrompt asks the chat model for durable facts from one
// turn. Reply format is a JSON array only, so the caller can parse
// it with ParseExtractedFacts.
func LLMExtractPrompt(userText, assistantText string) string {
	return "Extract durable facts about the user from this chat turn that are worth remembering long-term " +
		"(name, home, work, stable preferences, decisions). Ignore small talk and anything already stated as temporary. " +
		"Reply with a JSON array only, no other text. Each item: {\"kind\":\"fact\"|\"preference\"|\"project\"|\"person\"|\"decision\", " +
		"\"content\":\"...\"}. An empty array [] means nothing worth remembering.\n\nUser: " + userText +
		"\nAssistant: " + assistantText
}

// llmExtractedFact is one item of the LLM extraction reply.
type llmExtractedFact struct {
	Kind    string `json:"kind"`
	Content string `json:"content"`
}

// ParseExtractedFacts extracts the first JSON array of {kind,
// content} facts from a model reply, dropping empty or too-short
// contents. It never invents facts: unparseable input yields an
// error and the caller falls back to the rules.
func ParseExtractedFacts(raw string) ([]Memory, error) {
	start := strings.Index(raw, "[")
	end := strings.LastIndex(raw, "]")
	if start < 0 || end < 0 || end <= start {
		return nil, fmt.Errorf("memory: no JSON array in extraction reply")
	}
	var items []llmExtractedFact
	if err := json.Unmarshal([]byte(raw[start:end+1]), &items); err != nil {
		return nil, err
	}
	var out []Memory
	for _, it := range items {
		content := cleanExtracted(it.Content)
		if content == "" {
			continue
		}
		kind := strings.TrimSpace(it.Kind)
		if !validKind(kind) {
			kind = "fact"
		}
		out = append(out, Memory{Kind: kind, Content: content, Source: "front"})
	}
	return out, nil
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

// Package tokensaver implements RTK Token Saver + Caveman Mode
// (GOAL.md, adapted from 9Router (MIT), adapted to Go for Meguri).
//
// RTK compresses long chat history before it is sent upstream:
// system messages are always kept whole, the most recent turns are
// kept whole, and older turns are condensed to their first sentences
// (deterministic, no LLM call, no content sent anywhere). Caveman
// Mode prepends a terse-system prompt (5 levels) so replies come
// back short and dense.
//
// Token counts here are ESTIMATES (characters / 4, rounded up),
// labelled as such everywhere they are shown: Meguri never claims
// an exact upstream token count it did not receive from the
// upstream. The 20-40% (RTK) and up-to-65% (Caveman) figures in
// GOAL.md are 9Router's claims, not measured Meguri results; the
// settings page shows the measured estimate for the current chat
// instead.
package tokensaver

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"unicode/utf8"

	"github.com/21xthSerenade/meguri/internal/db"
	"github.com/21xthSerenade/meguri/internal/providers"
)

// Settings is the persisted Token Saver configuration. Both
// switches are OFF by default: the user opts in.
type Settings struct {
	RTKEnabled     bool `json:"rtk_enabled"`
	CavemanEnabled bool `json:"caveman_enabled"`
	// CavemanLevel is 1-5 (default 3). Out-of-range values are
	// clamped on load, never rejected.
	CavemanLevel int `json:"caveman_level"`
	// RTKThreshold is the history length (messages) above which RTK
	// starts condensing: 20, 50 or 100 (default 50). Shorter
	// histories are sent whole.
	RTKThreshold int `json:"rtk_threshold"`
}

func DefaultSettings() Settings {
	return Settings{RTKEnabled: false, CavemanEnabled: false, CavemanLevel: 3, RTKThreshold: 50}
}

func (s Settings) clamped() Settings {
	if s.CavemanLevel < 1 {
		s.CavemanLevel = 1
	}
	if s.CavemanLevel > 5 {
		s.CavemanLevel = 5
	}
	switch s.RTKThreshold {
	case 20, 50, 100:
	default:
		s.RTKThreshold = 50
	}
	return s
}

const (
	settingRTK       = "tokensaver:rtk_enabled"
	settingCaveman   = "tokensaver:caveman_enabled"
	settingLevel     = "tokensaver:caveman_level"
	settingThreshold = "tokensaver:rtk_threshold"
)

// Load reads the settings from the SQLite settings KV. A nil DB
// means "defaults, nothing persisted".
func Load(ctx context.Context, d *db.DB) Settings {
	st := DefaultSettings()
	if d == nil {
		return st
	}
	if v, found, err := d.GetSetting(ctx, settingRTK); err == nil && found {
		st.RTKEnabled = v == "true"
	}
	if v, found, err := d.GetSetting(ctx, settingCaveman); err == nil && found {
		st.CavemanEnabled = v == "true"
	}
	if v, found, err := d.GetSetting(ctx, settingLevel); err == nil && found {
		var n int
		if _, err := fmt.Sscanf(v, "%d", &n); err == nil {
			st.CavemanLevel = n
		}
	}
	if v, found, err := d.GetSetting(ctx, settingThreshold); err == nil && found {
		var n int
		if _, err := fmt.Sscanf(v, "%d", &n); err == nil {
			st.RTKThreshold = n
		}
	}
	return st.clamped()
}

// Save persists the settings.
func Save(ctx context.Context, d *db.DB, st Settings) error {
	if d == nil {
		return fmt.Errorf("tokensaver: no database")
	}
	st = st.clamped()
	if err := d.SetSetting(ctx, settingRTK, boolStr(st.RTKEnabled)); err != nil {
		return err
	}
	if err := d.SetSetting(ctx, settingCaveman, boolStr(st.CavemanEnabled)); err != nil {
		return err
	}
	if err := d.SetSetting(ctx, settingLevel, fmt.Sprintf("%d", st.CavemanLevel)); err != nil {
		return err
	}
	return d.SetSetting(ctx, settingThreshold, fmt.Sprintf("%d", st.RTKThreshold))
}

func boolStr(b bool) string {
	if b {
		return "true"
	}
	return "false"
}

// EstimateTokens estimates the token count of text as
// ceil(runes / 4). It is an estimate, never an exact count.
func EstimateTokens(text string) int {
	n := utf8.RuneCountInString(text)
	if n == 0 {
		return 0
	}
	return int(math.Ceil(float64(n) / 4))
}

// EstimateMessages sums the estimate over a message list.
func EstimateMessages(msgs []providers.Message) int {
	total := 0
	for _, m := range msgs {
		total += EstimateTokens(m.Content)
		// A small per-message overhead, matching the rough
		// OpenAI counting convention, kept visible in the math.
		total += 4
	}
	return total
}

// Stats describes what one Apply call did.
type Stats struct {
	Applied          bool `json:"applied"`
	RTKApplied       bool `json:"rtk_applied"`
	CavemanApplied   bool `json:"caveman_applied"`
	CavemanLevel     int  `json:"caveman_level,omitempty"`
	OriginalTokens   int  `json:"original_tokens_estimate"`
	CompressedTokens int  `json:"compressed_tokens_estimate"`
	SavedTokens      int  `json:"saved_tokens_estimate"`
	SavedPercent     int  `json:"saved_percent_estimate"`
	CondensedTurns   int  `json:"condensed_turns"`
}

// KeepRecent is how many of the most recent non-system turns RTK
// keeps whole.
const KeepRecent = 4

// MaxCondensedRunes caps one condensed turn.
const MaxCondensedRunes = 200

// condense keeps the first two sentences of a turn, capped at
// MaxCondensedRunes, and marks it as condensed. Short turns are
// returned unchanged.
func condense(text string) (string, bool) {
	runes := []rune(text)
	if len(runes) <= 120 {
		return text, false
	}
	// First two sentence ends (. ! ? followed by space or end).
	cut := len(runes)
	sentences := 0
	for i := 1; i < len(runes); i++ {
		if (runes[i-1] == '.' || runes[i-1] == '!' || runes[i-1] == '?') && (i == len(runes) || runes[i] == ' ' || runes[i] == '\n') {
			sentences++
			if sentences >= 2 {
				cut = i
				break
			}
		}
	}
	kept := runes[:cut]
	if len(kept) > MaxCondensedRunes {
		kept = kept[:MaxCondensedRunes]
	}
	out := strings.TrimSpace(string(kept))
	if out == "" {
		out = strings.TrimSpace(string(runes[:minInt(120, len(runes))]))
	}
	return "[condensed] " + out, true
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

// Compress applies RTK only: older turns condensed, recent turns
// and system messages kept whole. It never drops a turn entirely.
func Compress(msgs []providers.Message) ([]providers.Message, Stats) {
	original := EstimateMessages(msgs)
	out := make([]providers.Message, 0, len(msgs))
	// Index of non-system turns from the end.
	nonSystemSeen := 0
	// Walk backwards to mark which turns are "recent".
	recent := make(map[int]bool)
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Role == "system" {
			continue
		}
		if nonSystemSeen < KeepRecent {
			recent[i] = true
		}
		nonSystemSeen++
	}
	condensed := 0
	for i, m := range msgs {
		if m.Role == "system" || recent[i] {
			out = append(out, m)
			continue
		}
		short, did := condense(m.Content)
		if did {
			condensed++
		}
		out = append(out, providers.Message{Role: m.Role, Content: short, Parts: m.Parts})
	}
	compressed := EstimateMessages(out)
	saved := original - compressed
	percent := 0
	if original > 0 && saved > 0 {
		percent = saved * 100 / original
	}
	return out, Stats{
		RTKApplied:       condensed > 0,
		OriginalTokens:   original,
		CompressedTokens: compressed,
		SavedTokens:      saved,
		SavedPercent:     percent,
		CondensedTurns:   condensed,
	}
}

// CavemanPrompt returns the terse system instruction for a level
// (1 = mild, 5 = minimal). Higher levels save more reply tokens
// but lose more nuance; the level text says so.
func CavemanPrompt(level int) string {
	switch level {
	case 1:
		return "Answer concisely. Prefer short paragraphs and plain sentences; skip filler and restating the question."
	case 2:
		return "Answer briefly and densely. Short sentences, no filler, no restating the question, no preamble."
	case 3:
		return "Answer in short, dense sentences. No preamble, no filler, no restating the question. Keep every sentence load-bearing."
	case 4:
		return "Answer tersely: fragments and short clauses are fine. No preamble, no filler, no pleasantries. Maximum information per word."
	case 5:
		return "Minimal answers only. Fewest words that still answer correctly. No preamble, no filler, no pleasantries, no explanation unless asked."
	default:
		return CavemanPrompt(3)
	}
}

// Apply runs RTK and/or Caveman over a message list according to
// the settings, and reports what it did. With both switches off it
// returns the input unchanged.
func Apply(msgs []providers.Message, st Settings) ([]providers.Message, Stats) {
	st = st.clamped()
	if !st.RTKEnabled && !st.CavemanEnabled {
		return msgs, Stats{Applied: false, OriginalTokens: EstimateMessages(msgs), CompressedTokens: EstimateMessages(msgs)}
	}
	out := msgs
	stats := Stats{Applied: true, OriginalTokens: EstimateMessages(msgs)}
	if st.RTKEnabled && len(msgs) > st.RTKThreshold {
		var s Stats
		out, s = Compress(out)
		stats.RTKApplied = s.RTKApplied
		stats.CondensedTurns = s.CondensedTurns
	}
	if st.CavemanEnabled {
		prompt := CavemanPrompt(st.CavemanLevel)
		stats.CavemanApplied = true
		stats.CavemanLevel = st.CavemanLevel
		if len(out) > 0 && out[0].Role == "system" {
			out[0].Content = strings.TrimSpace(out[0].Content) + "\n" + prompt
		} else {
			withSys := make([]providers.Message, 0, len(out)+1)
			withSys = append(withSys, providers.Message{Role: "system", Content: prompt})
			withSys = append(withSys, out...)
			out = withSys
		}
	}
	stats.CompressedTokens = EstimateMessages(out)
	stats.SavedTokens = stats.OriginalTokens - stats.CompressedTokens
	if stats.OriginalTokens > 0 && stats.SavedTokens > 0 {
		stats.SavedPercent = stats.SavedTokens * 100 / stats.OriginalTokens
	}
	// Caveman adds a system prompt, so it can make the prompt
	// slightly larger; SavedTokens may go negative there, which is
	// honest: the saving is on the reply side, not the prompt.
	return out, stats
}

// MarshalSettings renders settings as JSON for the API.
func MarshalSettings(st Settings) ([]byte, error) {
	return json.Marshal(st)
}

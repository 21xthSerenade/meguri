package tokensaver

import (
	"strings"
	"testing"

	"github.com/21xthSerenade/meguri/internal/providers"
)

func msgs(texts ...string) []providers.Message {
	out := make([]providers.Message, 0, len(texts))
	for i, t := range texts {
		role := "user"
		if i%2 == 1 {
			role = "assistant"
		}
		out = append(out, providers.Message{Role: role, Content: t})
	}
	return out
}

func TestEstimateTokens(t *testing.T) {
	if EstimateTokens("") != 0 {
		t.Error("empty text should estimate 0")
	}
	if EstimateTokens("abcd") != 1 {
		t.Errorf("4 runes should estimate 1 token, got %d", EstimateTokens("abcd"))
	}
	if EstimateTokens("abcde") != 2 {
		t.Errorf("5 runes should estimate 2 tokens, got %d", EstimateTokens("abcde"))
	}
}

func TestCompressKeepsRecentAndSystem(t *testing.T) {
	long := strings.Repeat("This is a long sentence about many things. ", 20)
	in := []providers.Message{{Role: "system", Content: "Be helpful."}}
	in = append(in, msgs(long, long, long, long, long, long, "short recent", "short recent 2")...)
	out, stats := Compress(in)
	if len(out) != len(in) {
		t.Fatalf("Compress must never drop turns: %d -> %d", len(in), len(out))
	}
	if out[0].Content != "Be helpful." {
		t.Error("system message must stay whole")
	}
	if !strings.Contains(out[len(out)-1].Content, "short recent 2") {
		t.Error("most recent turn must stay whole")
	}
	if stats.CondensedTurns == 0 {
		t.Error("old long turns should be condensed")
	}
	if stats.SavedTokens <= 0 || stats.SavedPercent <= 0 {
		t.Errorf("compression should save tokens: %+v", stats)
	}
	if !strings.HasPrefix(out[1].Content, "[condensed]") {
		t.Errorf("old turn should be marked condensed: %q", out[1].Content)
	}
}

func TestCompressShortHistoryUnchanged(t *testing.T) {
	in := msgs("hi", "hello")
	out, stats := Compress(in)
	if stats.CondensedTurns != 0 {
		t.Errorf("short history should not condense: %+v", stats)
	}
	if len(out) != 2 || out[0].Content != "hi" {
		t.Errorf("short history changed: %+v", out)
	}
}

func TestCavemanPromptLevels(t *testing.T) {
	for lvl := 1; lvl <= 5; lvl++ {
		p := CavemanPrompt(lvl)
		if p == "" {
			t.Errorf("level %d has no prompt", lvl)
		}
	}
	if CavemanPrompt(1) == CavemanPrompt(5) {
		t.Error("level 1 and level 5 prompts must differ")
	}
	if CavemanPrompt(99) != CavemanPrompt(3) {
		t.Error("out-of-range level should fall back to 3")
	}
}

func TestApplyBothOffIsIdentity(t *testing.T) {
	in := msgs("hello world", "hi there")
	out, stats := Apply(in, Settings{})
	if stats.Applied {
		t.Error("both off must report not applied")
	}
	if len(out) != 2 || out[0].Content != "hello world" {
		t.Errorf("both off must not change messages: %+v", out)
	}
}

func TestApplyCavemanPrependsSystem(t *testing.T) {
	in := msgs("hello")
	out, stats := Apply(in, Settings{CavemanEnabled: true, CavemanLevel: 5})
	if !stats.CavemanApplied || stats.CavemanLevel != 5 {
		t.Errorf("caveman stats wrong: %+v", stats)
	}
	if len(out) != 2 || out[0].Role != "system" {
		t.Errorf("caveman should prepend a system message: %+v", out)
	}
	if !strings.Contains(out[0].Content, "Minimal answers") {
		t.Errorf("level 5 prompt missing: %q", out[0].Content)
	}
}

func TestApplyCavemanMergesIntoExistingSystem(t *testing.T) {
	in := []providers.Message{{Role: "system", Content: "Be helpful."}, {Role: "user", Content: "hi"}}
	out, _ := Apply(in, Settings{CavemanEnabled: true, CavemanLevel: 2})
	if len(out) != 2 {
		t.Fatalf("caveman must merge into existing system, not add one: %+v", out)
	}
	if !strings.Contains(out[0].Content, "Be helpful.") || !strings.Contains(out[0].Content, "briefly") {
		t.Errorf("system merge wrong: %q", out[0].Content)
	}
}

func TestApplyRTKAndCavemanTogether(t *testing.T) {
	long := strings.Repeat("Wordy sentence here. ", 30)
	// 25 messages clears the 20-message threshold, so RTK condenses.
	in := append(msgs(long, long, long, long, long, long, long, long, long, long, long, long, long, long, long, long, long, long, long, long, long, long, long, long), providers.Message{Role: "user", Content: "last question"})
	out, stats := Apply(in, Settings{RTKEnabled: true, CavemanEnabled: true, CavemanLevel: 3, RTKThreshold: 20})
	if !stats.RTKApplied || !stats.CavemanApplied {
		t.Errorf("both should apply: %+v", stats)
	}
	if out[0].Role != "system" {
		t.Errorf("caveman system prompt should be first: %+v", out)
	}
}

// RTK must not condense a history shorter than the threshold, even
// when enabled: the threshold is the "start condensing after" point.
func TestApplyRTKThresholdGate(t *testing.T) {
	long := strings.Repeat("Wordy sentence here. ", 30)
	in := append(msgs(long, long, long), providers.Message{Role: "user", Content: "last question"})
	_, stats := Apply(in, Settings{RTKEnabled: true, RTKThreshold: 20})
	if stats.RTKApplied {
		t.Errorf("RTK should not apply below the threshold: %+v", stats)
	}
	// An out-of-range threshold snaps to the 50 default.
	st := Settings{RTKThreshold: 7}.clamped()
	if st.RTKThreshold != 50 {
		t.Errorf("threshold should clamp to 50, got %d", st.RTKThreshold)
	}
}

package cli

import (
	"bytes"
	"strings"
	"testing"
)

func menuKeys(t *testing.T, input string) *KeyReader {
	t.Helper()
	return NewKeyReader(bytes.NewBufferString(input))
}

func TestRunMenuArrows(t *testing.T) {
	m := Menu{
		Header: []string{"Meguri"},
		Items: []MenuItem{
			{Label: "Web UI"},
			{Label: "Terminal Chat"},
			{Label: "Run in Background"},
			{Label: "Exit"},
		},
	}
	var out bytes.Buffer
	got := RunMenu(menuKeys(t, "\x1b[B\r"), &out, m)
	if got != 1 {
		t.Errorf("got %d, want 1 (down + enter)", got)
	}
	if !strings.Contains(out.String(), "Terminal Chat") {
		t.Errorf("menu output does not list the items")
	}
}

func TestRunMenuWrapAndDigits(t *testing.T) {
	m := Menu{
		Items: []MenuItem{
			{Label: "One"},
			{Label: "Two"},
			{Label: "Three"},
		},
	}
	var out bytes.Buffer
	// Up from the first item wraps to the last.
	if got := RunMenu(menuKeys(t, "\x1b[A\r"), &out, m); got != 2 {
		t.Errorf("up-wrap: got %d, want 2", got)
	}
	// Digit 2 moves the selection, Enter confirms.
	if got := RunMenu(menuKeys(t, "2\r"), &out, m); got != 1 {
		t.Errorf("digit: got %d, want 1", got)
	}
}

func TestRunMenuCancel(t *testing.T) {
	m := Menu{Items: []MenuItem{{Label: "One"}, {Label: "Two"}}}
	var out bytes.Buffer
	if got := RunMenu(menuKeys(t, "\x03"), &out, m); got != -1 {
		t.Errorf("Ctrl+C: got %d, want -1", got)
	}
	if got := RunMenu(menuKeys(t, "\x1b"), &out, m); got != -1 {
		t.Errorf("Esc: got %d, want -1", got)
	}
}

func TestRunMenuSkipsDisabled(t *testing.T) {
	m := Menu{Items: []MenuItem{
		{Label: "Auto"},
		{Label: "─ groq ─", Disabled: true},
		{Label: "groq · model-a"},
		{Label: "groq · model-b"},
	}}
	var out bytes.Buffer
	// Down from Auto must skip the group header and land on model-a.
	if got := RunMenu(menuKeys(t, "\x1b[B\r"), &out, m); got != 2 {
		t.Errorf("got %d, want 2 (header skipped)", got)
	}
}

func TestRunInlineList(t *testing.T) {
	items := []MenuItem{
		{Label: "Auto"},
		{Label: "Fast"},
		{Label: "Smart"},
		{Label: "─ groq ─", Disabled: true},
		{Label: "groq · openai/gpt-oss-120b"},
	}
	var out bytes.Buffer
	// Down twice from Auto lands on Smart (index 2).
	if got := RunInlineList(menuKeys(t, "\x1b[B\x1b[B\r"), &out, items); got != 2 {
		t.Errorf("got %d, want 2", got)
	}
	// Esc cancels and the list is erased (output holds clear codes).
	out.Reset()
	if got := RunInlineList(menuKeys(t, "\x1b"), &out, items); got != -1 {
		t.Errorf("Esc: got %d, want -1", got)
	}
	if !strings.Contains(out.String(), "\x1b[K") {
		t.Errorf("expected erase codes in output")
	}
}

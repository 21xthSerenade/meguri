package cli

import (
	"bytes"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestFormatStatusBar(t *testing.T) {
	// Wide: wordmark + model left, totals right-aligned.
	got := FormatStatusBar("auto", 150, 0.00005, true, 80, false)
	if !strings.HasPrefix(got, "Meguri Chat · auto") || !strings.HasSuffix(got, "150 tokens · est. $0.00005") {
		t.Errorf("wide bar = %q", got)
	}
	if utf8.RuneCountInString(got) != 80 {
		t.Errorf("wide bar len = %d, want 80", utf8.RuneCountInString(got))
	}
	// No price: tokens only.
	got = FormatStatusBar("gemini-3.8-flash", 150, 0, false, 80, false)
	if !strings.HasSuffix(got, "150 tokens") || strings.Contains(got, "est.") {
		t.Errorf("unpriced bar = %q", got)
	}
	// Narrow/unknown width: single line.
	got = FormatStatusBar("auto", 150, 0.00005, true, 0, false)
	if got != "Meguri Chat · auto · 150 tokens · est. $0.00005" {
		t.Errorf("narrow bar = %q", got)
	}
	// TTY: the wordmark is styled but the visible width is unchanged.
	got = FormatStatusBar("auto", 150, 0.00005, true, 80, true)
	if !strings.Contains(got, "\x1b[1m\x1b[33mMeguri Chat\x1b[0m") {
		t.Errorf("tty bar has no styled wordmark: %q", got)
	}
	if utf8.RuneCountInString(stripANSI(got)) != 80 {
		t.Errorf("tty bar visible len = %d, want 80", utf8.RuneCountInString(stripANSI(got)))
	}
}

func TestSplashLines(t *testing.T) {
	// Wide: the big banner (ASCII art), centered, plus the hint.
	lines := splashLines(100)
	if len(lines) < 6 || !strings.Contains(lines[0], "__") {
		t.Fatalf("wide splash = %q", lines)
	}
	joined := strings.Join(lines, "\n")
	if !strings.Contains(joined, "One endpoint · every provider") ||
		!strings.Contains(joined, "/model to switch models") {
		t.Errorf("wide splash has no tagline/hint: %q", lines)
	}
	for _, line := range lines {
		if utf8.RuneCountInString(line) > 100 {
			t.Errorf("splash line overflows: %q", line)
		}
	}
	// Medium: wordmark + rule, centered.
	lines = splashLines(60)
	joined = strings.Join(lines, "\n")
	if !strings.Contains(joined, "Meguri Chat") || !strings.Contains(joined, "─") {
		t.Errorf("medium splash = %q", lines)
	}
	// Narrow: plain wordmark.
	lines = splashLines(40)
	if lines[0] != "Meguri Chat" {
		t.Errorf("narrow splash = %q", lines)
	}
	// Unknown width: no centering, still a splash.
	lines = splashLines(0)
	if lines[0] != "Meguri Chat" {
		t.Errorf("unknown-width splash = %q", lines)
	}
}

func TestWrapHanging(t *testing.T) {
	// Continuation lines align under the text, never under the prefix.
	text := "one two three four five six seven eight nine ten eleven twelve"
	lines := wrapHanging(text, "You › ", 20)
	if len(lines) < 3 {
		t.Fatalf("wrapped = %q", lines)
	}
	if !strings.HasPrefix(lines[0], "You › ") {
		t.Errorf("first line = %q", lines[0])
	}
	for i, line := range lines[1:] {
		if !strings.HasPrefix(line, "      ") || strings.HasPrefix(line, "       ") {
			t.Errorf("line %d = %q, want 6-space indent", i+1, line)
		}
		if len(line) > 20 {
			t.Errorf("line %d overflows: %q", i+1, line)
		}
	}
	// The text survives intact, word for word.
	if got := strings.Join(lines, " "); !strings.Contains(got, "eleven twelve") {
		t.Errorf("wrapped text lost words: %q", lines)
	}
	// A single long word is hard-split, never dropped.
	lines = wrapHanging("aaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "You › ", 20)
	if len(lines) != 3 || lines[0] != "You › aaaaaaaaaaaaaa" {
		t.Errorf("long word = %q", lines)
	}
	// No width: one line per explicit line, no wrapping.
	lines = wrapHanging("hello\nworld", "You › ", 0)
	if len(lines) != 2 || lines[0] != "You › hello" || lines[1] != "      world" {
		t.Errorf("no-width wrap = %q", lines)
	}
}

func TestStreamWrapper(t *testing.T) {
	// Words arrive in pieces; the wrapper never splits a word and
	// indents continuation lines under the text column.
	var buf bytes.Buffer
	w := newStreamWrapper(&buf, "Meguri › ", 20)
	for _, chunk := range []string{"one two th", "ree four five six", " seven eight"} {
		w.Write(chunk)
	}
	w.Flush()
	out := stripANSI(buf.String())
	lines := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
	if len(lines) < 3 {
		t.Fatalf("wrapped stream = %q", lines)
	}
	for _, line := range lines[1:] {
		if !strings.HasPrefix(line, "         ") {
			t.Errorf("continuation = %q, want 9-space indent", line)
		}
	}
	if !strings.Contains(out, "three four") || !strings.Contains(out, "seven eight") {
		t.Errorf("stream lost words: %q", out)
	}
	// Explicit newlines break the line.
	buf.Reset()
	w = newStreamWrapper(&buf, "Meguri › ", 40)
	w.Write("line one\nline two")
	w.Flush()
	out = stripANSI(buf.String())
	if !strings.Contains(out, "line one\r\n") || !strings.Contains(out, "line two") {
		t.Errorf("newline handling = %q", out)
	}
}

func TestScreenTTY(t *testing.T) {
	var buf bytes.Buffer
	s := newScreen(&buf, true, 80, 24)
	if !s.region {
		t.Fatal("region should be active for an 80x24 TTY")
	}
	s.start("Meguri Chat · auto")
	out := buf.String()
	if !strings.Contains(out, "\x1b[2;24r") {
		t.Errorf("start has no scroll region: %q", out)
	}
	if !strings.Contains(out, "\x1b[1;1H") || !strings.Contains(out, "Meguri Chat · auto") {
		t.Errorf("start did not draw the bar: %q", out)
	}
	buf.Reset()
	s.drawBar("Meguri Chat · fast · 10 tokens")
	out = buf.String()
	if !strings.Contains(out, "\x1b[s\x1b[1;1H\x1b[K") || !strings.Contains(out, "\x1b[u") {
		t.Errorf("drawBar did not save/restore the cursor: %q", out)
	}
	buf.Reset()
	s.showSplash()
	if !strings.Contains(buf.String(), "One endpoint · every provider") {
		t.Errorf("splash missing: %q", buf.String())
	}
	buf.Reset()
	s.clearSplash("Meguri Chat · auto")
	out = buf.String()
	if !strings.Contains(out, "\x1b[2J") || !strings.Contains(out, "\x1b[2;24r") {
		t.Errorf("clearSplash did not clear and re-set the region: %q", out)
	}
	buf.Reset()
	s.stop()
	if !strings.Contains(buf.String(), "\x1b[r") {
		t.Errorf("stop did not reset the region: %q", buf.String())
	}
}

func TestScreenPlain(t *testing.T) {
	var buf bytes.Buffer
	s := newScreen(&buf, false, 0, 0)
	s.start("Meguri Chat · auto")
	s.showSplash()
	s.drawBar("Meguri Chat · fast")
	s.clearSplash("Meguri Chat · auto")
	s.stop()
	if strings.Contains(buf.String(), "\x1b") {
		t.Errorf("plain screen emitted escape codes: %q", buf.String())
	}
	if !strings.Contains(buf.String(), "Meguri Chat") {
		t.Errorf("plain screen printed no splash: %q", buf.String())
	}
}

func TestPopupClosesCleanly(t *testing.T) {
	srv := fakeServer(t)
	defer srv.Close()
	// Type "/m" (popup opens, 1 item), then Esc: the popup rows must
	// be erased — the output carries the erase sequence (move up +
	// clear line), not just a dropped popup.
	out := runREPL(t, srv, "/m\x1b/exit\n")
	if !strings.Contains(out, "\x1b[1A\r\x1b[K") {
		t.Errorf("Esc did not erase the popup rows:\n%s", stripANSI(out))
	}
	// Type "/m" then "x" (no command matches "/mx"): the popup must
	// be erased the moment the match disappears.
	out = runREPL(t, srv, "/mx\x1b/exit\n")
	if !strings.Contains(out, "\x1b[1A\r\x1b[K") {
		t.Errorf("no-match did not erase the popup rows:\n%s", stripANSI(out))
	}
}

func TestPopupMakesRoom(t *testing.T) {
	// Regression: the popup used to draw over the chat history above
	// the prompt, wiping the last reply off the screen (closing it
	// left blank rows). Opening it must first push the prompt down
	// with blank lines, so the popup lands on fresh rows.
	// (Driven at the editor level: a scripted byte stream cannot
	// produce a lone Esc — the key reader turns ESC+byte into Alt+key
	// when the next byte is already buffered.)
	var out bytes.Buffer
	ed := newLineEditor(NewKeyReader(bytes.NewBufferString("")), &out, true, 80)
	ed.buf = []rune("/")
	ed.refreshPopup()
	ed.redraw()
	// "/" opens the popup with all 5 commands: 5 blank lines, then
	// the popup draw (move up 5) — the room is made before the draw.
	room := "\r\n\r\n\r\n\r\n\r\n\x1b[5A"
	if !strings.Contains(out.String(), room) {
		t.Errorf("popup did not make room before drawing:\n%q", out.String())
	}
	// Close it (the Esc path) and reopen: the reserved rows are
	// reused, so no second batch of blank lines is printed.
	ed.erasePopup()
	ed.buf = []rune("/")
	ed.refreshPopup()
	ed.redraw()
	if n := strings.Count(out.String(), room); n != 1 {
		t.Errorf("popup room-making sequence found %d times, want 1:\n%q", n, out.String())
	}
	// Non-TTY: no room is made (there is no screen to protect).
	var out2 bytes.Buffer
	ed2 := newLineEditor(NewKeyReader(bytes.NewBufferString("")), &out2, false, 80)
	ed2.buf = []rune("/")
	ed2.refreshPopup()
	ed2.redraw()
	if strings.Contains(out2.String(), room) {
		t.Errorf("non-TTY editor made popup room:\n%q", out2.String())
	}
}

func TestREPLSplashAndDivider(t *testing.T) {
	srv := fakeServer(t)
	defer srv.Close()
	out := runREPL(t, srv, "Hello\n/exit\n")
	plain := stripANSI(out)
	// Fresh chat: the splash banner is shown.
	if !strings.Contains(plain, "Meguri Chat") {
		t.Errorf("splash missing:\n%s", plain)
	}
	// The exchange is a message block with a divider after the reply.
	if !strings.Contains(plain, "Meguri › Hi there!") {
		t.Errorf("assistant block missing:\n%s", plain)
	}
	if !strings.Contains(plain, "─") {
		t.Errorf("divider missing:\n%s", plain)
	}
	// Plain mode: the status bar is a header line, the footer a line.
	if !strings.Contains(plain, "Meguri Chat · auto") {
		t.Errorf("status line missing:\n%s", plain)
	}
}

func TestREPLModelChangeRefreshesBar(t *testing.T) {
	srv := fakeServer(t)
	defer srv.Close()
	out := runREPL(t, srv, "/model fast\nHello\n/exit\n")
	plain := stripANSI(out)
	if !strings.Contains(plain, "Model: fast") {
		t.Errorf("model change missing:\n%s", plain)
	}
	if !strings.Contains(plain, "Hi there!") {
		t.Errorf("chat after the model change failed:\n%s", plain)
	}
}

func TestRefreshBarPicksUpModel(t *testing.T) {
	// TTY only: the pinned bar shows the live current model.
	var buf bytes.Buffer
	r := &REPL{
		Out:   &buf,
		Model: "auto",
		TTY:   true,
	}
	r.SetWidth(80)
	r.SetHeight(24)
	r.screen = newScreen(&buf, true, 80, 24)
	r.screen.start(r.statusBarText())
	buf.Reset()
	r.Model = "fast"
	r.refreshBar()
	if !strings.Contains(buf.String(), "Meguri Chat") || !strings.Contains(buf.String(), "fast") {
		t.Errorf("bar did not pick up the new model: %q", buf.String())
	}
}

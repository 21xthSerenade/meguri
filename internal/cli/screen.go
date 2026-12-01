// Screen management for Meguri Chat (v0.2.1): the pinned status bar,
// the first-open splash, and hanging-indent wrapping.
//
// Two modes:
//   - TTY (stdout is a terminal): a DECSTBM scroll region (rows
//     2..height) keeps row 1 as a pinned status bar; the chat scrolls
//     below it. The splash is cleared on the first message.
//   - Plain (piped / tests): no escape codes at all — the status bar
//     is a header line, the footer a footer line, and the splash is
//     plain text.
package cli

import (
	"fmt"
	"io"
	"strings"
	"unicode/utf8"
)

// --- status bar ---

// FormatStatusBar renders the pinned status bar: "Meguri Chat" + the
// live current model on the left, session tokens + estimated cost on
// the right. width is the terminal width (0 = unknown): the totals are
// right-aligned when there is room, otherwise everything goes on one
// line. When tty is true the wordmark is bold amber (the rest is
// plain); the padding math always counts visible characters only.
func FormatStatusBar(model string, tokens int, cost float64, hasPrice bool, width int, tty bool) string {
	right := fmt.Sprintf("%d tokens", tokens)
	if hasPrice {
		right += " · est. " + FormatCost(cost)
	}
	leftPlain := "Meguri Chat"
	if model != "" {
		leftPlain += " · " + model
	}
	left := leftPlain
	if tty {
		left = ansiBold + ansiAmber + "Meguri Chat" + ansiReset
		if model != "" {
			left += " · " + model
		}
	}
	if width > utf8.RuneCountInString(leftPlain)+utf8.RuneCountInString(right)+2 {
		pad := width - utf8.RuneCountInString(leftPlain) - utf8.RuneCountInString(right)
		return left + strings.Repeat(" ", pad) + right
	}
	return leftPlain + " · " + right
}

// dividerLine is the thin rule between two exchanges. In a TTY it is
// dimmed; width 0 (unknown) falls back to 60 columns.
func dividerLine(width int, tty bool) string {
	if width <= 0 {
		width = 60
	}
	line := strings.Repeat("─", width)
	if tty {
		return ansiDim + line + ansiReset
	}
	return line
}

// --- splash ---

// splashArt is the big "Meguri Chat" banner (large terminals only).
var splashArt = []string{
	` __  __                  _   ____ _           _   `,
	`|  \/  | ___  __ _ _   _| |_| ___| |__   __ _| |_ `,
	`| |\/| |/ _ \/ _' | | | | __| |   | '_ \ / _' | __|`,
	`| |  | |  __/ (_| | |_| | |_| |___| | | | (_| | |_ `,
	`|_|  |_|\___|\__, |\__,_|\__|\____|_| |_|\__,_|\__|`,
	`             |___/                                `,
}

// splashLines returns the splash for a terminal of this width:
// the big banner on wide terminals, a centered wordmark + rule on
// medium ones, and a plain wordmark on narrow ones — always centered
// when the width is known. The hint lines are part of the splash, so
// a fresh chat needs no other header.
func splashLines(width int) []string {
	if width <= 0 {
		return []string{"Meguri Chat", "Type a message to start · /model to switch models · /help for commands"}
	}
	if width >= 78 {
		art := make([]string, 0, len(splashArt)+3)
		for _, line := range splashArt {
			art = append(art, centerLine(line, width))
		}
		art = append(art, "", centerLine("One endpoint · every provider", width),
			centerLine("Type a message to start · /model to switch models · /help for commands", width))
		return art
	}
	if width >= 48 {
		rule := strings.Repeat("─", 24)
		return []string{
			centerLine(rule, width),
			centerLine("Meguri Chat", width),
			centerLine(rule, width),
			"",
			centerLine("One endpoint · every provider", width),
			centerLine("Type a message to start · /model to switch models · /help for commands", width),
		}
	}
	return []string{
		"Meguri Chat",
		"One endpoint · every provider",
		"Type a message to start · /model to switch models",
	}
}

func centerLine(s string, width int) string {
	n := utf8.RuneCountInString(s)
	if n >= width {
		return s
	}
	return strings.Repeat(" ", (width-n)/2) + s
}

// --- hanging-indent wrapping ---

func runeLen(s string) int { return utf8.RuneCountInString(s) }

// splitRunes cuts the first n runes off s.
func splitRunes(s string, n int) (string, string) {
	r := []rune(s)
	if len(r) <= n {
		return s, ""
	}
	return string(r[:n]), string(r[n:])
}

// wrapHanging wraps text to width, prefixing the first line with
// prefix and aligning continuation lines under the text column (never
// under the prefix). Explicit newlines are kept; a word longer than a
// line is hard-split. When there is no room to wrap (width <= 0, or
// the prefix eats the line), each explicit line is returned as-is.
func wrapHanging(text, prefix string, width int) []string {
	indent := strings.Repeat(" ", runeLen(prefix))
	cap := width - runeLen(prefix)
	if width <= 0 || cap < 10 {
		out := []string{}
		for i, line := range strings.Split(text, "\n") {
			if i == 0 {
				out = append(out, prefix+line)
			} else {
				out = append(out, indent+line)
			}
		}
		return out
	}
	var lines []string
	for _, para := range strings.Split(text, "\n") {
		if strings.TrimSpace(para) == "" {
			lines = append(lines, "")
			continue
		}
		var cur string
		flush := func() {
			if cur != "" {
				lines = append(lines, cur)
				cur = ""
			}
		}
		for _, word := range strings.Fields(para) {
			// Hard-split a word that cannot fit on one line at all.
			for runeLen(word) > cap {
				flush()
				chunk, rest := splitRunes(word, cap)
				lines = append(lines, chunk)
				word = rest
			}
			if cur == "" {
				cur = word
				continue
			}
			if runeLen(cur)+1+runeLen(word) <= cap {
				cur += " " + word
				continue
			}
			flush()
			cur = word
		}
		flush()
	}
	for i := range lines {
		if lines[i] == "" {
			continue // blank line stays blank
		}
		if i == 0 {
			lines[i] = prefix + lines[i]
		} else {
			lines[i] = indent + lines[i]
		}
	}
	return lines
}

// streamWrapper wraps a streamed reply at word boundaries while it
// arrives: it holds back the last (possibly incomplete) word, so a
// word is never split across lines, and continuation lines are
// indented under the text column. The prefix ("Meguri › ") is printed
// by the caller before the first Write; this wrapper only handles the
// wrapping after it.
type streamWrapper struct {
	out        io.Writer
	indent     string
	cap        int
	line       string // current line, buffered (not printed yet)
	word       []rune // word being built
	needSpace  bool
	needIndent bool
}

func newStreamWrapper(out io.Writer, prefix string, width int) *streamWrapper {
	cap := width - runeLen(prefix)
	if cap < 10 {
		cap = 1 << 30 // no wrapping when the width is unknown
	}
	return &streamWrapper{
		out:    out,
		indent: strings.Repeat(" ", runeLen(prefix)),
		cap:    cap,
	}
}

// Write feeds streamed text through the wrapper.
func (w *streamWrapper) Write(s string) {
	for _, r := range s {
		switch r {
		case '\n':
			w.flushWord()
			w.emitLine()
		case ' ', '\t':
			w.flushWord()
			if w.line != "" {
				w.needSpace = true
			}
		case '\r':
			// ignore: streams use \n
		default:
			w.word = append(w.word, r)
		}
	}
}

func (w *streamWrapper) flushWord() {
	if len(w.word) == 0 {
		return
	}
	word := string(w.word)
	w.word = w.word[:0]
	w.addWord(word)
}

func (w *streamWrapper) addWord(word string) {
	for runeLen(word) > w.cap {
		if w.line != "" {
			w.emitLine()
		}
		chunk, rest := splitRunes(word, w.cap)
		w.printIndentIfNeeded()
		fmt.Fprint(w.out, chunk)
		fmt.Fprint(w.out, "\r\n")
		w.line = ""
		w.needSpace = false
		w.needIndent = true
		word = rest
	}
	if w.line == "" {
		w.printIndentIfNeeded()
		w.line = word
		w.needSpace = false
		return
	}
	sep := 0
	if w.needSpace {
		sep = 1
	}
	if runeLen(w.line)+sep+runeLen(word) <= w.cap {
		if w.needSpace {
			w.line += " "
		}
		w.line += word
	} else {
		w.emitLine()
		w.printIndentIfNeeded()
		w.line = word
	}
	w.needSpace = false
}

func (w *streamWrapper) printIndentIfNeeded() {
	if w.needIndent {
		fmt.Fprint(w.out, w.indent)
		w.needIndent = false
	}
}

// emitLine prints the buffered line and starts a fresh one.
func (w *streamWrapper) emitLine() {
	fmt.Fprint(w.out, w.line)
	fmt.Fprint(w.out, "\r\n")
	w.line = ""
	w.needSpace = false
	w.needIndent = true
}

// Flush prints whatever is left in the buffer (no trailing newline;
// the caller ends the line).
func (w *streamWrapper) Flush() {
	w.flushWord()
	if w.line != "" {
		fmt.Fprint(w.out, w.line)
		w.line = ""
	}
}

// --- the screen ---

// screen owns the chat's terminal layout.
type screen struct {
	out io.Writer
	tty bool
	// region is true when the scroll region is active (TTY with a
	// usable size). Without it the bar is a plain first line.
	region bool
	width  int
	height int
	splash bool // the splash is currently on screen
}

func newScreen(out io.Writer, tty bool, width, height int) *screen {
	s := &screen{out: out, tty: tty, width: width, height: height}
	s.region = tty && height >= 8 && width >= 20
	return s
}

// start sets the scroll region (rows 2..height, so row 1 stays put)
// and draws the status bar.
func (s *screen) start(bar string) {
	if !s.tty {
		return
	}
	if s.region {
		fmt.Fprintf(s.out, "\x1b[2;%dr", s.height)
		fmt.Fprint(s.out, "\x1b[2;1H")
	}
	s.drawBar(bar)
	if !s.region {
		// No room to pin the bar: it is a plain first line.
		fmt.Fprintln(s.out, bar)
	}
}

// drawBar rewrites the pinned status bar in place. In plain mode (or
// without a region) it does nothing — the bar is a printed line.
func (s *screen) drawBar(bar string) {
	if !s.region {
		return
	}
	fmt.Fprint(s.out, "\x1b[s\x1b[1;1H\x1b[K"+bar+"\x1b[u")
}

// showSplash prints the first-open splash and remembers it is there.
func (s *screen) showSplash() {
	for _, line := range splashLines(s.width) {
		fmt.Fprintln(s.out, line)
	}
	s.splash = true
}

// clearSplash removes the splash on the first message: in a TTY the
// whole screen is cleared and the bar redrawn (the typed prompt line
// goes with it — the message is re-printed as a formatted block).
// In plain mode the splash is just scrollback, so nothing happens.
func (s *screen) clearSplash(bar string) {
	if !s.splash {
		return
	}
	s.splash = false
	if !s.region {
		return
	}
	fmt.Fprint(s.out, ansiClearScreen)
	fmt.Fprintf(s.out, "\x1b[2;%dr", s.height)
	fmt.Fprint(s.out, "\x1b[2;1H")
	s.drawBar(bar)
}

// stop resets the scroll region and clears the screen, so the menu
// that follows draws on a clean terminal.
func (s *screen) stop() {
	if !s.region {
		return
	}
	fmt.Fprint(s.out, "\x1b[r"+ansiClearScreen)
}

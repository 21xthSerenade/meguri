// Menus: the chooser shown by bare `meguri`, the resume prompt and the
// in-chat model list. All navigation is arrow keys (Up/Down + Enter,
// Esc to cancel) with a number fallback (1-9 moves the selection).
// Rendering is plain ANSI: clear-screen redraws for full-screen menus,
// cursor-up redraws for inline lists inside the chat.
package cli

import (
	"fmt"
	"io"
	"strings"
)

// MenuItem is one row of a menu. Disabled rows are group headers: they
// are shown but can never be selected.
type MenuItem struct {
	Label    string
	Disabled bool
}

// Menu is a full-screen chooser: a header block above the items.
type Menu struct {
	Header []string // lines printed above the items
	Items  []MenuItem
}

const (
	ansiClearScreen = "\x1b[2J\x1b[H"
	ansiBold        = "\x1b[1m"
	ansiAmber       = "\x1b[33m"
	ansiDim         = "\x1b[2m"
	ansiReset       = "\x1b[0m"
)

// moveUp returns the escape code that moves the cursor up n lines.
func moveUp(n int) string {
	if n <= 0 {
		return ""
	}
	return fmt.Sprintf("\x1b[%dA", n)
}

// selectable returns the indexes of the selectable items, in order.
func selectable(items []MenuItem) []int {
	var out []int
	for i, it := range items {
		if !it.Disabled {
			out = append(out, i)
		}
	}
	return out
}

// renderMenu writes the whole menu with cur (an index into items)
// highlighted.
func renderMenu(w io.Writer, m Menu, cur int) {
	var b strings.Builder
	b.WriteString(ansiClearScreen)
	for _, line := range m.Header {
		b.WriteString(line)
		b.WriteString("\r\n")
	}
	b.WriteString("\r\n")
	for i, it := range m.Items {
		if it.Disabled {
			b.WriteString(ansiDim + it.Label + ansiReset + "\r\n")
			continue
		}
		if i == cur {
			b.WriteString(ansiBold + ansiAmber + "★ " + it.Label + ansiReset + "\r\n")
		} else {
			b.WriteString("☆ " + it.Label + "\r\n")
		}
	}
	b.WriteString("\r\n(↑↓ to choose · Enter to confirm · 1-9 quick pick · Ctrl+C to exit)\r\n")
	_, _ = io.WriteString(w, b.String())
}

// RunMenu shows a full-screen menu and returns the index of the chosen
// item, or -1 when the user cancels (Ctrl+C, Esc, or EOF).
func RunMenu(in *KeyReader, out io.Writer, m Menu) int {
	sel := selectable(m.Items)
	if len(sel) == 0 {
		return -1
	}
	pos := 0
	cur := sel[0]
	renderMenu(out, m, cur)
	for {
		key, err := in.ReadKey()
		if err != nil {
			return -1
		}
		switch key.Kind {
		case KeyCtrlC, KeyCtrlD, KeyEsc, KeyEOF:
			return -1
		case KeyUp:
			pos = (pos - 1 + len(sel)) % len(sel)
			cur = sel[pos]
			renderMenu(out, m, cur)
		case KeyDown:
			pos = (pos + 1) % len(sel)
			cur = sel[pos]
			renderMenu(out, m, cur)
		case KeyEnter:
			return cur
		case KeyRune:
			if n := digitIndex(key.Rune, len(sel)); n >= 0 {
				pos = n
				cur = sel[pos]
				renderMenu(out, m, cur)
			}
		}
	}
}

// digitIndex turns a pressed digit into a selection position (0-based),
// or -1 when the digit does not name an item.
func digitIndex(r rune, count int) int {
	if r >= '1' && r <= '9' {
		if n := int(r - '1'); n < count {
			return n
		}
	}
	return -1
}

// drawInlineList writes items starting at the cursor position, one per
// line, with cur highlighted. The cursor ends at the end of the last
// row. Every row is cleared before it is written, so this doubles as
// the redraw: callers move the cursor back up first.
func drawInlineList(w io.Writer, items []MenuItem, cur int) {
	var b strings.Builder
	for i, it := range items {
		b.WriteString("\r\x1b[K")
		if it.Disabled {
			b.WriteString(ansiDim + it.Label + ansiReset)
		} else if i == cur {
			b.WriteString(ansiBold + ansiAmber + "★ " + it.Label + ansiReset)
		} else {
			b.WriteString("☆ " + it.Label)
		}
		if i < len(items)-1 {
			b.WriteString("\r\n")
		}
	}
	_, _ = io.WriteString(w, b.String())
}

// eraseInlineList wipes the rows the list occupied. The cursor ends at
// the first row of the erased block.
func eraseInlineList(w io.Writer, rows int) {
	var b strings.Builder
	b.WriteString(moveUp(rows - 1))
	for row := 0; row < rows; row++ {
		b.WriteString("\r\x1b[K")
		if row < rows-1 {
			b.WriteString("\r\n")
		}
	}
	b.WriteString(moveUp(rows - 1))
	_, _ = io.WriteString(w, b.String())
}

// RunInlineList shows items at the current cursor position (inside the
// chat, below the prompt) and returns the chosen index, or -1 on cancel.
// It never clears the screen: on exit it erases the list lines, so the
// chat transcript stays intact.
func RunInlineList(in *KeyReader, out io.Writer, items []MenuItem) int {
	sel := selectable(items)
	if len(sel) == 0 {
		return -1
	}
	pos := 0
	drawInlineList(out, items, sel[pos])
	for {
		key, err := in.ReadKey()
		if err != nil {
			eraseInlineList(out, len(items))
			return -1
		}
		switch key.Kind {
		case KeyCtrlC, KeyCtrlD, KeyEsc, KeyEOF:
			eraseInlineList(out, len(items))
			return -1
		case KeyUp:
			pos = (pos - 1 + len(sel)) % len(sel)
			_, _ = io.WriteString(out, moveUp(len(items)-1))
			drawInlineList(out, items, sel[pos])
		case KeyDown:
			pos = (pos + 1) % len(sel)
			_, _ = io.WriteString(out, moveUp(len(items)-1))
			drawInlineList(out, items, sel[pos])
		case KeyEnter:
			eraseInlineList(out, len(items))
			return sel[pos]
		case KeyRune:
			if n := digitIndex(key.Rune, len(sel)); n >= 0 {
				pos = n
				_, _ = io.WriteString(out, moveUp(len(items)-1))
				drawInlineList(out, items, sel[pos])
			}
		}
	}
}

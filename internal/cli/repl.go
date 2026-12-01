// Terminal Chat: the interactive REPL. It streams answers from the
// local Meguri server, keeps a persistent footer (session tokens +
// estimated cost), offers slash commands with an arrow-key popup, and
// saves every message to history the moment it happens.
//
// The REPL never talks to a provider directly — every chat goes through
// Client.ChatStream to the server. It also never reads an API key.
package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/21xthSerenade/meguri/internal/config"
	"github.com/21xthSerenade/meguri/internal/provider"
)

// replCommands is the slash-command list, in the order the popup shows.
var replCommands = []struct {
	Name string
	Desc string
}{
	{"model", "Change model"},
	{"reset", "Start a new chat"},
	{"help", "Show commands"},
	{"usage", "Show today's usage"},
	{"exit", "Leave the chat"},
}

// ParseCommand splits "/name arg..." into its name and argument. It
// returns ok=false when the input is not a slash command.
func ParseCommand(input string) (name, arg string, ok bool) {
	input = strings.TrimSpace(input)
	if !strings.HasPrefix(input, "/") {
		return "", "", false
	}
	rest := strings.TrimSpace(input[1:])
	if rest == "" {
		return "", "", false
	}
	name, arg, _ = strings.Cut(rest, " ")
	return name, strings.TrimSpace(arg), true
}

// FormatCost renders an estimated cost like "$0.00005".
func FormatCost(cost float64) string {
	s := strconv.FormatFloat(cost, 'f', 6, 64)
	s = strings.TrimRight(s, "0")
	s = strings.TrimRight(s, ".")
	if s == "" || s == "-" {
		s = "0"
	}
	return "$" + s
}

// FormatFooter renders the persistent footer: "Meguri Chat" on the left,
// the session totals on the right. The cost only shows when the session
// has priced usage (hasPrice); otherwise it is just the token count.
// width is the terminal width (0 = unknown): the totals are right-
// aligned when there is room, otherwise everything goes on one line.
func FormatFooter(tokens int, cost float64, hasPrice bool, width int) string {
	right := fmt.Sprintf("%d tokens", tokens)
	if hasPrice {
		right += " · est. " + FormatCost(cost)
	}
	left := "Meguri Chat"
	if width > len(left)+len(right)+2 {
		return left + strings.Repeat(" ", width-len(left)-len(right)) + right
	}
	return left + " · " + right
}

// REPL is one interactive chat session.
type REPL struct {
	Client  *Client
	Config  *config.Config
	History *History
	In      *KeyReader
	Out     io.Writer

	// Session state. Model is the selected alias or concrete model id.
	Model    string
	Messages []provider.Message
	Session  string
	// Tokens and Cost are the session totals shown in the footer.
	Tokens   int
	Cost     float64
	hasPrice bool

	width  int // terminal width for the footer (0 = unknown)
	height int // terminal height (0 = unknown)
	// TTY is true when Out is a terminal: the chat uses the pinned
	// status bar, the splash and the screen layout. Piped output stays
	// plain (header + footer lines, no escape codes).
	TTY         bool
	screen      *screen
	splashShown bool
}

// SetWidth tells the REPL the terminal width for footer alignment.
func (r *REPL) SetWidth(width int) { r.width = width }

// SetHeight tells the REPL the terminal height for the scroll region.
func (r *REPL) SetHeight(height int) { r.height = height }

// statusBarText renders the current status bar (or footer line).
func (r *REPL) statusBarText() string {
	return FormatStatusBar(r.Model, r.Tokens, r.Cost, r.hasPrice, r.width, r.TTY)
}

// refreshBar redraws the pinned status bar (TTY only).
func (r *REPL) refreshBar() {
	if r.TTY && r.screen != nil {
		r.screen.drawBar(r.statusBarText())
	}
}

// costFor estimates one reply's cost from the config price table. It
// returns 0 when the model has no price entry.
func (r *REPL) costFor(model string, u Usage) float64 {
	p, ok := r.Config.PriceForModel(model)
	if !ok {
		return 0
	}
	return float64(u.PromptTokens)*p.Input/1e6 + float64(u.CompletionTokens)*p.Output/1e6
}

func (r *REPL) printFooter() {
	if r.TTY {
		// The "footer" is the pinned status bar at the top.
		r.refreshBar()
		return
	}
	fmt.Fprintln(r.Out, FormatFooter(r.Tokens, r.Cost, r.hasPrice, r.width))
}

// Run starts the chat loop. It returns nil on a clean exit (/exit,
// Ctrl+C, Ctrl+D, EOF).
func (r *REPL) Run(ctx context.Context) error {
	r.screen = newScreen(r.Out, r.TTY, r.width, r.height)
	if r.TTY {
		r.screen.start(r.statusBarText())
	} else {
		fmt.Fprintln(r.Out, r.statusBarText())
	}
	if len(r.Messages) > 0 {
		// Resumed chat: no splash, just the resume line.
		fmt.Fprintf(r.Out, "Resumed last chat (%d messages, %d tokens).\r\n", len(r.Messages), r.Tokens)
		fmt.Fprintln(r.Out, "Type / for commands. Ctrl+C or /exit to quit.")
	} else {
		// First open of an empty chat: the splash banner.
		r.screen.showSplash()
		r.splashShown = true
	}
	ed := newLineEditor(r.In, r.Out, r.TTY, r.width)
	for {
		res := ed.readLine()
		if res.exit {
			r.screen.stop()
			return nil
		}
		if res.cmd != "" {
			if done := r.execCommand(ctx, res.cmd, res.arg); done {
				r.screen.stop()
				return nil
			}
			continue
		}
		if strings.TrimSpace(res.text) == "" {
			continue
		}
		r.sendMessage(ctx, res.text)
	}
}

// sendMessage sends one user turn to the server and streams the reply.
//
// The exchange is a message block: "You ›" (hanging-indent wrapped),
// a blank line, "Meguri ›" (streamed, wrapped the same way), a divider
// and a blank line before the next exchange. In a TTY the typed prompt
// line was erased on Enter, so the "You ›" block is printed here; in
// plain mode the prompt echo is already in the transcript, so it is
// not printed twice.
func (r *REPL) sendMessage(ctx context.Context, text string) {
	text = strings.TrimSpace(text)
	if text == "" {
		return
	}
	if r.splashShown {
		r.screen.clearSplash(r.statusBarText())
		r.splashShown = false
	}
	r.Messages = append(r.Messages, provider.Message{Role: "user", Content: text})
	_ = r.History.Append(Record{
		Session: r.Session, Time: time.Now(),
		Role: "user", Model: r.Model, Content: text,
	})
	if r.TTY {
		for _, line := range wrapHanging(text, "You › ", r.width) {
			fmt.Fprintln(r.Out, line)
		}
	}
	fmt.Fprintln(r.Out, "")
	fmt.Fprint(r.Out, "Meguri › ")
	wrapper := newStreamWrapper(r.Out, "Meguri › ", r.width)
	var reply strings.Builder
	usage, concreteModel, finished, err := r.Client.ChatStream(ctx, r.Model, r.Messages, func(s string) {
		reply.WriteString(s)
		wrapper.Write(s)
	})
	wrapper.Flush()
	if err != nil && !errors.Is(err, ErrStreamInterrupted) {
		// Nothing was streamed: report it and keep the session going.
		// The user message stays in context, so sending the next one
		// retries it.
		fmt.Fprintf(r.Out, "\r\nError: %s\r\n", err)
		r.printFooter()
		return
	}
	content := reply.String()
	if !finished {
		fmt.Fprint(r.Out, "\r\n(stream interrupted)")
	}
	fmt.Fprint(r.Out, "\r\n")
	fmt.Fprintln(r.Out, dividerLine(r.width, r.TTY))
	fmt.Fprintln(r.Out, "")
	cost := r.costFor(concreteModel, usage)
	r.Tokens += usage.TotalTokens
	if cost > 0 {
		r.Cost += cost
		r.hasPrice = true
	}
	r.Messages = append(r.Messages, provider.Message{Role: "assistant", Content: content})
	_ = r.History.Append(Record{
		Session: r.Session, Time: time.Now(),
		Role: "assistant", Model: concreteModel, Content: content,
		Usage: &usage, Cost: cost,
	})
	r.printFooter()
}

// execCommand runs one slash command. It returns true when the REPL
// should exit.
func (r *REPL) execCommand(ctx context.Context, name, arg string) bool {
	switch name {
	case "exit":
		return true
	case "help":
		fmt.Fprintln(r.Out, "Commands:")
		for _, c := range replCommands {
			fmt.Fprintf(r.Out, "  /%-6s %s\r\n", c.Name, c.Desc)
		}
	case "reset":
		r.Session = NewSessionID(time.Now())
		r.Messages = nil
		r.Tokens = 0
		r.Cost = 0
		r.hasPrice = false
		fmt.Fprintln(r.Out, "Started a new chat.")
		r.printFooter()
	case "usage":
		r.showUsage(ctx)
	case "model":
		if arg != "" {
			r.setModel(arg)
		} else {
			r.pickModel(ctx)
		}
	default:
		fmt.Fprintf(r.Out, "Unknown command: /%s — type /help for commands.\r\n", name)
	}
	return false
}

// showUsage prints today's usage from the server.
func (r *REPL) showUsage(ctx context.Context) {
	u, err := r.Client.UsageToday(ctx)
	if err != nil {
		fmt.Fprintf(r.Out, "Usage unavailable: %s\r\n", err)
		return
	}
	if len(u) == 0 {
		fmt.Fprintln(r.Out, "No usage today yet.")
		return
	}
	total := 0
	names := make([]string, 0, len(u))
	for name := range u {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		p := u[name]
		total += p.Tokens
		fmt.Fprintf(r.Out, "  %-10s %d requests · %d tokens (in %d · out %d)\r\n",
			name, p.Requests, p.Tokens, p.PromptTokens, p.CompletionTokens)
	}
	fmt.Fprintf(r.Out, "Today total: %d tokens\r\n", total)
}

// setModel switches to an alias or a concrete model id, after checking
// it exists. An unknown name prints suggestions instead of failing.
func (r *REPL) setModel(name string) {
	lower := strings.ToLower(name)
	for alias := range r.Config.Router.Aliases {
		if strings.ToLower(alias) == lower {
			r.Model = alias
			fmt.Fprintf(r.Out, "Model: %s\r\n", alias)
			r.refreshBar()
			return
		}
	}
	models, err := r.Client.Models(context.Background())
	if err == nil {
		for _, m := range models {
			if m.ID == name || strings.ToLower(m.ID) == lower {
				r.Model = m.ID
				fmt.Fprintf(r.Out, "Model: %s\r\n", m.ID)
				r.refreshBar()
				return
			}
		}
	}
	fmt.Fprintf(r.Out, "Unknown model: %s\r\n", name)
	var similar []string
	for alias := range r.Config.Router.Aliases {
		if strings.Contains(strings.ToLower(alias), lower) {
			similar = append(similar, alias)
		}
	}
	if err == nil {
		for _, m := range models {
			if strings.Contains(strings.ToLower(m.ID), lower) && len(similar) < 5 {
				similar = append(similar, m.ID)
			}
		}
	}
	if len(similar) > 0 {
		fmt.Fprintf(r.Out, "Did you mean: %s\r\n", strings.Join(similar, ", "))
	}
	fmt.Fprintln(r.Out, "Type /model to see available models.")
}

// orderedAliases returns the alias names with auto/fast/smart first,
// then the rest alphabetically.
func orderedAliases(aliases map[string][]string) []string {
	var rest []string
	for name := range aliases {
		if name != "auto" && name != "fast" && name != "smart" {
			rest = append(rest, name)
		}
	}
	sort.Strings(rest)
	out := make([]string, 0, len(aliases))
	for _, pinned := range []string{"auto", "fast", "smart"} {
		if _, ok := aliases[pinned]; ok {
			out = append(out, pinned)
		}
	}
	return append(out, rest...)
}

func titleCase(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

// pickModel opens the model list (aliases on top, then concrete models
// grouped per provider) and switches to the chosen one.
func (r *REPL) pickModel(ctx context.Context) {
	models, err := r.Client.Models(ctx)
	if err != nil {
		fmt.Fprintf(r.Out, "Cannot list models: %s\r\n", err)
		return
	}
	var items []MenuItem
	values := map[int]string{}
	for _, alias := range orderedAliases(r.Config.Router.Aliases) {
		values[len(items)] = alias
		items = append(items, MenuItem{Label: titleCase(alias)})
	}
	var providers []string
	byProvider := map[string][]string{}
	for _, m := range models {
		if _, ok := byProvider[m.Provider]; !ok {
			providers = append(providers, m.Provider)
		}
		byProvider[m.Provider] = append(byProvider[m.Provider], m.ID)
	}
	for _, p := range providers {
		items = append(items, MenuItem{Label: "─ " + p + " ─", Disabled: true})
		for _, id := range byProvider[p] {
			values[len(items)] = id
			items = append(items, MenuItem{Label: p + " · " + id})
		}
	}
	fmt.Fprintln(r.Out, "Models — aliases first, then per provider (↑↓ to choose, Esc to cancel):")
	chosen := RunInlineList(r.In, r.Out, items)
	if r.TTY {
		// Erase the header line above the (now erased) list, so the
		// chat transcript keeps only the result.
		fmt.Fprint(r.Out, moveUp(1)+"\r\x1b[K\r\n")
	}
	if chosen < 0 {
		fmt.Fprintln(r.Out, "Model unchanged.")
		return
	}
	r.Model = values[chosen]
	fmt.Fprintf(r.Out, "Model: %s\r\n", r.Model)
	r.refreshBar()
}

// --- line editor with the / popup ---

// lineResult is what one readLine call returns.
type lineResult struct {
	text string // submitted message ("" when a command or exit)
	cmd  string // slash command to run ("" when a message or exit)
	arg  string // command argument
	exit bool   // leave the chat
}

// lineEditor reads one input line with arrow-key popup support.
type lineEditor struct {
	in  *KeyReader
	out io.Writer
	buf []rune
	// tty is true on a real terminal: Enter erases the prompt line
	// (the message is re-printed as a formatted block). Piped input
	// keeps the prompt echo in the transcript.
	tty   bool
	width int // terminal width, for wrapped-prompt erasure

	popupOpen  bool
	popupItems []int // indexes into replCommands
	popupSel   int
	popupRows  int // rows currently drawn (len of popupItems when open)
	popupRoom  int // blank rows reserved above the prompt for the popup
}

func newLineEditor(in *KeyReader, out io.Writer, tty bool, width int) *lineEditor {
	return &lineEditor{in: in, out: out, tty: tty, width: width}
}

// popupFilter returns the command indexes matching the text after "/".
func popupFilter(text string) []int {
	var out []int
	for i, c := range replCommands {
		if strings.HasPrefix(c.Name, text) {
			out = append(out, i)
		}
	}
	return out
}

// refreshPopup recomputes the popup from the buffer: open while the
// buffer starts with "/" and at least one command matches. Closing
// the popup erases its rows (see closePopup).
func (e *lineEditor) refreshPopup() {
	text := string(e.buf)
	if !strings.HasPrefix(text, "/") {
		e.closePopup()
		return
	}
	items := popupFilter(strings.TrimPrefix(text, "/"))
	if len(items) == 0 {
		e.closePopup()
		return
	}
	wasOpen := e.popupOpen
	e.popupItems = items
	e.popupOpen = true
	e.popupRows = len(items)
	e.popupSel = 0
	if !wasOpen && e.tty {
		// The popup draws over the prompt line, so first make room:
		// blank lines push the prompt down, and the popup lands on
		// those blank rows instead of overwriting the chat history
		// above it (opening the popup used to wipe the last reply
		// off the screen, and closing it left blank rows behind).
		// Room already reserved for this line is reused, so
		// closing and reopening the popup does not push the
		// prompt down again.
		if need := len(items) - e.popupRoom; need > 0 {
			fmt.Fprint(e.out, strings.Repeat("\r\n", need))
			e.popupRoom = len(items)
		}
	}
}

// closePopup closes the popup, erasing its drawn rows first when it
// was open. (v0.2.0 bug: the Esc and no-match paths dropped the popup
// without erasing, leaving stale lines on screen.)
func (e *lineEditor) closePopup() {
	if e.popupRows > 0 {
		e.erasePopup()
		return
	}
	e.popupOpen = false
	e.popupItems = nil
	e.popupRows = 0
}

// redraw rewrites the popup (if open) and the prompt line, starting from
// the first popup row. The cursor ends at the end of the prompt line.
func (e *lineEditor) redraw() {
	var b strings.Builder
	if e.popupRows > 0 {
		b.WriteString(moveUp(e.popupRows))
		for i, ci := range e.popupItems {
			b.WriteString("\r\x1b[K")
			marker := "  "
			if i == e.popupSel {
				marker = "› "
			}
			b.WriteString(marker + "/" + replCommands[ci].Name + " — " + replCommands[ci].Desc)
			b.WriteString("\r\n")
		}
	}
	b.WriteString("\r\x1b[K")
	b.WriteString("You › ")
	b.WriteString(string(e.buf))
	_, _ = io.WriteString(e.out, b.String())
}

// erasePopup removes the popup rows, leaving the prompt line intact.
func (e *lineEditor) erasePopup() {
	if e.popupRows == 0 {
		return
	}
	var b strings.Builder
	b.WriteString(moveUp(e.popupRows))
	for i := 0; i < e.popupRows; i++ {
		b.WriteString("\r\x1b[K\r\n")
	}
	_, _ = io.WriteString(e.out, b.String())
	e.popupOpen = false
	e.popupItems = nil
	e.popupRows = 0
}

// promptRows is how many terminal rows the prompt line occupies
// (it wraps on long input). 1 when the width is unknown.
func (e *lineEditor) promptRows() int {
	if !e.tty || e.width <= 0 {
		return 1
	}
	total := runeLen("You › ") + len(e.buf)
	rows := (total + e.width - 1) / e.width
	if rows < 1 {
		rows = 1
	}
	return rows
}

// finish ends the line: erase the popup and move to a fresh line. In
// a TTY the prompt line itself is erased too (it may have wrapped
// over several rows) — the message is re-printed as a formatted
// "You ›" block by sendMessage.
func (e *lineEditor) finish() {
	e.erasePopup()
	e.popupRoom = 0 // the prompt moves to a fresh line; room is remade
	if e.tty {
		rows := e.promptRows()
		if rows > 1 {
			fmt.Fprint(e.out, moveUp(rows-1))
		}
		for i := 0; i < rows; i++ {
			fmt.Fprint(e.out, "\r\x1b[K")
			if i < rows-1 {
				fmt.Fprint(e.out, "\r\n")
			}
		}
	}
	fmt.Fprint(e.out, "\r\n")
}

// readLine reads one line. Enter submits the buffer (or runs the popup's
// selected command); Ctrl+C, Ctrl+D on an empty buffer, and EOF leave
// the chat.
func (e *lineEditor) readLine() lineResult {
	e.buf = nil
	e.refreshPopup()
	e.redraw()
	for {
		key, err := e.in.ReadKey()
		if err != nil {
			return lineResult{exit: true}
		}
		switch key.Kind {
		case KeyCtrlC, KeyEOF:
			e.finish()
			return lineResult{exit: true}
		case KeyCtrlD:
			if len(e.buf) == 0 {
				e.finish()
				return lineResult{exit: true}
			}
		case KeyEnter:
			if e.popupOpen && len(e.popupItems) > 0 {
				cmd := replCommands[e.popupItems[e.popupSel]].Name
				e.buf = nil
				e.finish()
				return lineResult{cmd: cmd}
			}
			text := string(e.buf)
			e.buf = nil
			e.finish()
			if name, arg, ok := ParseCommand(text); ok {
				return lineResult{cmd: name, arg: arg}
			}
			return lineResult{text: text}
		case KeyBackspace:
			if len(e.buf) > 0 {
				e.buf = e.buf[:len(e.buf)-1]
				e.refreshPopup()
			}
			e.redraw()
		case KeyUp:
			if e.popupOpen && len(e.popupItems) > 0 {
				e.popupSel = (e.popupSel - 1 + len(e.popupItems)) % len(e.popupItems)
				e.redraw()
			}
		case KeyDown:
			if e.popupOpen && len(e.popupItems) > 0 {
				e.popupSel = (e.popupSel + 1) % len(e.popupItems)
				e.redraw()
			}
		case KeyEsc:
			if e.popupOpen {
				e.erasePopup()
				e.redraw()
			}
		case KeyTab:
			// Complete the popup's selection into the buffer.
			if e.popupOpen && len(e.popupItems) > 0 {
				e.buf = []rune("/" + replCommands[e.popupItems[e.popupSel]].Name)
				e.refreshPopup()
				e.redraw()
			}
		case KeyRune:
			e.buf = append(e.buf, key.Rune)
			e.refreshPopup()
			e.redraw()
		}
	}
}

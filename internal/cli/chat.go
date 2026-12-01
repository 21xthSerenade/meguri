// Chat orchestration: loading the config, making sure a server is
// reachable, the resume prompt, and the stateful chooser menu behind
// bare `meguri`.
//
// One-shot chat is stateless (no history); interactive chat resumes the
// last session when the user asks it to. A server started by this
// process keeps running after the chat exits — it is only stopped from
// the menu (Stop WebUI / Exit) or by Ctrl+C there.
package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/21xthSerenade/meguri/internal/config"
	"github.com/21xthSerenade/meguri/internal/provider"
)

// Options for RunChat (`meguri chat`).
type Options struct {
	ConfigPath string
	Listen     string // overrides the config file
	Model      string // -m flag, "" means the default model
	OneShot    string // positional prompt, "" means interactive
	OneShotSet bool
	Version    string
	SelfExe    string
}

// terminal owns the input reader and the raw mode it may be in.
type terminal struct {
	in  *KeyReader
	out io.Writer
	raw *terminalState
}

func setupTerminal() *terminal {
	t := &terminal{out: os.Stdout, in: NewKeyReader(os.Stdin)}
	if IsTerminal(os.Stdin) {
		if st, err := MakeRaw(os.Stdin); err == nil {
			t.raw = st
		}
	}
	return t
}

func (t *terminal) restore() {
	if t.raw != nil {
		_ = RestoreTerminal(os.Stdin, t.raw)
		t.raw = nil
	}
}

func (t *terminal) width() int {
	if w, _, err := TerminalSize(os.Stdout); err == nil && w > 0 {
		return w
	}
	return 0
}

func (t *terminal) height() int {
	if _, h, err := TerminalSize(os.Stdout); err == nil && h > 0 {
		return h
	}
	return 0
}

// signalCleanup is installed once per process: on SIGINT/SIGTERM it
// restores the terminal and stops a server this process started, then
// exits. (In raw mode Ctrl+C arrives as a byte instead, so this mostly
// covers the cooked-mode fallback and external signals.)
var (
	signalOnce    sync.Once
	signalCleanup func()
)

func installSignalHandler(cleanup func()) {
	signalOnce.Do(func() {
		signalCleanup = cleanup
		ch := make(chan os.Signal, 2)
		signal.Notify(ch, syscall.SIGINT, syscall.SIGTERM)
		go func() {
			<-ch
			if signalCleanup != nil {
				signalCleanup()
			}
			os.Exit(130)
		}()
	})
}

func clearScreen(w io.Writer) {
	fmt.Fprint(w, ansiClearScreen)
}

// loadChatConfig loads the config for chat/menu, applying a listen
// override. It prints the same error the server prints when the file
// is missing or broken.
func loadChatConfig(configPath, listen string) (*config.Config, error) {
	cfg, err := config.Load(configPath)
	if err != nil {
		return nil, fmt.Errorf("config: %v\n  copy configs/meguri.example.yaml to %s and fill in your keys", err, configPath)
	}
	if strings.TrimSpace(listen) != "" {
		cfg.Listen = listen
	}
	return cfg, nil
}

// DefaultModel picks the model an interactive chat starts with: the
// "auto" alias when it exists, otherwise the first alias, otherwise
// the first concrete model the server lists.
func DefaultModel(cfg *config.Config, models []Model) string {
	if _, ok := cfg.Router.Aliases["auto"]; ok {
		return "auto"
	}
	if aliases := orderedAliases(cfg.Router.Aliases); len(aliases) > 0 {
		return aliases[0]
	}
	if len(models) > 0 {
		return models[0].ID
	}
	return ""
}

// validateModel checks that name is an alias or a concrete model the
// server lists. It returns the canonical name (alias as configured, or
// the exact model id) or an error with suggestions.
func validateModel(ctx context.Context, cfg *config.Config, client *Client, name string) (string, error) {
	lower := strings.ToLower(name)
	for alias := range cfg.Router.Aliases {
		if strings.ToLower(alias) == lower {
			return alias, nil
		}
	}
	models, err := client.Models(ctx)
	if err != nil {
		return "", fmt.Errorf("cannot list models: %w", err)
	}
	for _, m := range models {
		if m.ID == name || strings.ToLower(m.ID) == lower {
			return m.ID, nil
		}
	}
	var similar []string
	for alias := range cfg.Router.Aliases {
		if strings.Contains(strings.ToLower(alias), lower) {
			similar = append(similar, alias)
		}
	}
	for _, m := range models {
		if strings.Contains(strings.ToLower(m.ID), lower) && len(similar) < 5 {
			similar = append(similar, m.ID)
		}
	}
	msg := fmt.Sprintf("unknown model: %s", name)
	if len(similar) > 0 {
		msg += fmt.Sprintf("\nDid you mean: %s", strings.Join(similar, ", "))
	}
	msg += "\nRun `meguri chat` and type /model to see available models."
	return "", errors.New(msg)
}

// runInteractiveChat runs the REPL against an already-reachable server.
// It shows the resume prompt when a previous session exists. It returns
// when the user leaves the chat. The screen is cleared on entering the
// chat (v0.2.1: a clean terminal, no leftover menu).
func runInteractiveChat(ctx context.Context, term *terminal, cfg *config.Config, client *Client, model string) {
	clearScreen(term.out)
	history := NewHistory(HistoryPath)
	repl := &REPL{
		Client:  client,
		Config:  cfg,
		History: history,
		In:      term.in,
		Out:     term.out,
		Model:   model,
		Session: NewSessionID(time.Now()),
		TTY:     IsTerminal(os.Stdout),
	}
	repl.SetWidth(term.width())
	repl.SetHeight(term.height())

	if last, err := history.LastSession(); err == nil && last != nil && len(last.Messages) > 0 {
		when := last.Started.Format("2006-01-02 15:04")
		if last.Started.Format("2006-01-02") == time.Now().Format("2006-01-02") {
			when = "today " + last.Started.Format("15:04")
		}
		choice := RunMenu(term.in, term.out, Menu{
			Header: []string{
				"========================================",
				" Meguri Chat",
				"========================================",
				fmt.Sprintf("Last chat found (%s, %d messages, model %s).", when, len(last.Messages), model),
			},
			Items: []MenuItem{
				{Label: "Continue last chat"},
				{Label: "Start new chat"},
			},
		})
		if choice == -1 {
			return
		}
		if choice == 0 {
			repl.Messages = last.Messages
			repl.Session = last.ID
			repl.Tokens = last.Tokens
			repl.Cost = last.Cost
			repl.hasPrice = last.Cost > 0
		}
	}
	_ = repl.Run(ctx)
}

// runOneShot sends one prompt and prints the streamed answer, nothing
// else. It is stateless: no history, no footer, no resume prompt.
func runOneShot(ctx context.Context, client *Client, model, prompt string) int {
	var wrote bool
	_, _, finished, err := client.ChatStream(ctx, model,
		[]provider.Message{{Role: "user", Content: prompt}},
		func(s string) {
			wrote = true
			fmt.Print(s)
		})
	if err != nil && !errors.Is(err, ErrStreamInterrupted) {
		fmt.Fprintf(os.Stderr, "Error: %s\n", err)
		return 1
	}
	if !finished {
		fmt.Fprint(os.Stderr, "\n(stream interrupted)\n")
	}
	if wrote {
		fmt.Println()
	}
	return 0
}

// RunChat implements `meguri chat`. It returns a process exit code.
func RunChat(ctx context.Context, opts Options) int {
	term := setupTerminal()
	defer term.restore()

	cfg, err := loadChatConfig(opts.ConfigPath, opts.Listen)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	baseURL := BaseURLFromListen(cfg.Listen)

	var serverCmd *exec.Cmd
	installSignalHandler(func() {
		term.restore()
		StopServer(serverCmd)
	})
	started, cmd, err := EnsureServer(ctx, opts.SelfExe, opts.ConfigPath, baseURL)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	serverCmd = cmd

	client := NewClient(baseURL)

	model := opts.Model
	if model == "" {
		models, err := client.Models(ctx)
		if err != nil {
			fmt.Fprintf(os.Stderr, "Cannot list models: %s\n", err)
			return 1
		}
		model = DefaultModel(cfg, models)
		if model == "" {
			fmt.Fprintln(os.Stderr, "No models available: check the server config.")
			return 1
		}
	} else if canonical, err := validateModel(ctx, cfg, client, model); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	} else {
		model = canonical
	}

	if opts.OneShotSet {
		return runOneShot(ctx, client, model, opts.OneShot)
	}
	runInteractiveChat(ctx, term, cfg, client, model)
	if started {
		fmt.Fprintf(os.Stderr, "Server still running at %s — stop it from the menu (`meguri`) or with Ctrl+C.\n", baseURL)
	}
	return 0
}

// usageSummary builds the "Providers: N · Requests today: M · Tokens
// today: T" line for the running menu. Errors are swallowed: the line
// is informational only.
func usageSummary(ctx context.Context, cfg *config.Config, client *Client) string {
	totalReq, totalTok := 0, 0
	if u, err := client.UsageToday(ctx); err == nil {
		for _, p := range u {
			totalReq += p.Requests
			totalTok += p.Tokens
		}
	}
	return fmt.Sprintf(" Providers: %d · Requests today: %d · Tokens today: %d",
		len(cfg.Providers), totalReq, totalTok)
}

// RunMenuLoop implements bare `meguri`: the stateful chooser loop. It
// returns a process exit code. The screen is cleared on start (v0.2.1).
func RunMenuLoop(ctx context.Context, configPath, listen, version, selfExe string) int {
	term := setupTerminal()
	defer term.restore()

	clearScreen(term.out)
	cfg, err := loadChatConfig(configPath, listen)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	baseURL := BaseURLFromListen(cfg.Listen)
	client := NewClient(baseURL)

	var serverCmd *exec.Cmd
	startedByUs := false
	installSignalHandler(func() {
		term.restore()
		StopServer(serverCmd)
	})

	for {
		if client.Alive(ctx) {
			// Server-running menu.
			choice := RunMenu(term.in, term.out, Menu{
				Header: []string{
					"========================================",
					" Meguri AI Router (" + version + ")",
					" Server: " + baseURL + " — running",
					usageSummary(ctx, cfg, client),
					"========================================",
				},
				Items: []MenuItem{
					{Label: "Open Meguri Chat"},
					{Label: "Stop WebUI"},
					{Label: "Hide in Background"},
					{Label: "Exit"},
				},
			})
			switch choice {
			case 0: // Open Meguri Chat
				models, err := client.Models(ctx)
				if err != nil {
					fmt.Fprintf(os.Stderr, "Cannot list models: %s\n", err)
					continue
				}
				runInteractiveChat(ctx, term, cfg, client, DefaultModel(cfg, models))
			case 1, 3: // Stop WebUI / Exit
				if startedByUs {
					StopServer(serverCmd)
					serverCmd = nil
					startedByUs = false
				}
				clearScreen(term.out)
				return 0
			case 2: // Hide in Background
				return 0
			default: // -1: Ctrl+C / Esc / EOF
				if startedByUs {
					StopServer(serverCmd)
				}
				clearScreen(term.out)
				return 0
			}
			continue
		}

		// Initial menu (server not running).
		choice := RunMenu(term.in, term.out, Menu{
			Header: []string{
				"========================================",
				" Meguri AI Router (" + version + ")",
				" Server: " + baseURL,
				"========================================",
			},
			Items: []MenuItem{
				{Label: "Web UI (Open in Browser)"},
				{Label: "Terminal Chat (Interactive CLI)"},
				{Label: "Run in Background"},
				{Label: "Exit"},
			},
		})
		switch choice {
		case 0: // Web UI
			started, cmd, err := EnsureServer(ctx, selfExe, configPath, baseURL)
			if err != nil {
				fmt.Fprintln(os.Stderr, err)
				continue
			}
			if started {
				serverCmd, startedByUs = cmd, true
			}
			openDashboard(baseURL)
		case 1: // Terminal Chat
			started, cmd, err := EnsureServer(ctx, selfExe, configPath, baseURL)
			if err != nil {
				fmt.Fprintln(os.Stderr, err)
				continue
			}
			if started {
				serverCmd, startedByUs = cmd, true
			}
			openDashboard(baseURL)
			models, err := client.Models(ctx)
			if err != nil {
				fmt.Fprintf(os.Stderr, "Cannot list models: %s\n", err)
				continue
			}
			runInteractiveChat(ctx, term, cfg, client, DefaultModel(cfg, models))
		case 2: // Run in Background
			started, cmd, err := EnsureServer(ctx, selfExe, configPath, baseURL)
			if err != nil {
				fmt.Fprintln(os.Stderr, err)
				return 1
			}
			if started {
				serverCmd, startedByUs = cmd, true
			}
			fmt.Fprintf(term.out, "Server running at %s\r\n", baseURL)
			return 0
		default: // 3 (Exit) or -1 (Ctrl+C / Esc / EOF)
			return 0
		}
	}
}

// openDashboard tries to open the dashboard in a browser. When that
// fails (common on Termux) it prints the URL instead — never an error.
func openDashboard(baseURL string) {
	url := strings.TrimRight(baseURL, "/") + "/"
	if err := OpenBrowser(url); err != nil {
		fmt.Fprintf(os.Stderr, "Open the dashboard at %s\n", url)
	}
}

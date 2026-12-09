package agent

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// Real browser fetch (C14): fetch_page via a real headless Chrome
// when one is installed, honest GET-only fallback when it is not.
//
// The browser runs the user's linked page in headless Chrome
// (--dump-dom): JavaScript executes, the rendered DOM is returned
// and stripped to text, so JS-rendered pages work — unlike the
// plain GET in fetch.go, which only sees the raw HTML. No new Go
// dependency is needed: Chrome itself is the browser, driven over
// its CLI (chromedp would add a heavy dependency and a go 1.26
// requirement for no benefit here).
//
// Availability: Chrome is found via MEGURI_CHROME_BIN /
// CHROME_BIN, then the usual binary names on PATH, then the
// Playwright browser cache (~/.cache/ms-playwright). On a device
// with no Chrome (e.g. a phone), FetchPageRendered falls back to
// the GET fetch and reports mode "get-only" — it never claims a
// browser ran. FetchPage itself stays GET-only and is labelled
// "fetch_page (GET only, no browser)" in the tool definitions.
//
// SSRF: the host is pre-checked public (same as the GET path) and
// Chrome is told to resolve it to the pinned public IP via
// --host-resolver-rules, so a rebinding DNS answer cannot steer
// the browser at a private address either. Chrome runs with its
// own temporary profile (--user-data-dir under os.TempDir) and a
// 30s timeout; its stderr is discarded (Chrome is noisy on
// stderr even on success).

// chromeBinOverride is a test hook: when set, FindChromeBinary
// returns it ("" means "no Chrome", to force the GET fallback in
// tests). Production leaves it unset and discovery runs.
var chromeBinOverride *string

// FindChromeBinary returns the headless-Chrome binary to use, or
// "" when none is installed.
func FindChromeBinary() string {
	if chromeBinOverride != nil {
		return *chromeBinOverride
	}
	if bin := strings.TrimSpace(os.Getenv("MEGURI_CHROME_BIN")); bin != "" {
		return bin
	}
	if bin := strings.TrimSpace(os.Getenv("CHROME_BIN")); bin != "" {
		return bin
	}
	for _, name := range []string{"chromium", "chromium-browser", "google-chrome", "google-chrome-stable", "chrome", "headless_shell"} {
		if bin, err := exec.LookPath(name); err == nil {
			return bin
		}
	}
	if home, err := os.UserHomeDir(); err == nil {
		for _, pattern := range []string{
			".cache/ms-playwright/chromium_headless_shell-*/chrome-headless-shell-linux64/chrome-headless-shell",
			".cache/ms-playwright/chromium-*/chrome-linux64/chrome",
			".cache/ms-playwright/chromium-*/chrome-linux/chrome",
		} {
			if matches, _ := filepath.Glob(filepath.Join(home, pattern)); len(matches) > 0 {
				return matches[0]
			}
		}
	}
	return ""
}

// FetchPageRendered fetches rawURL and returns its readable text
// plus the mode that produced it: "browser" when headless Chrome
// rendered the page, "get-only" when no Chrome was available (or
// the browser run failed) and the plain GET fetch was used
// instead. The mode is part of the result so callers — the plan
// step note, the tool result, the UI — can say which one ran and
// never call the GET path a browser.
func FetchPageRendered(ctx context.Context, rawURL string) (text, mode string, err error) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "", "", fmt.Errorf("agent: fetch_page needs an http(s) URL")
	}
	if !fetchPageAllowPrivate {
		if err := checkFetchHostPublic(ctx, u.Hostname()); err != nil {
			return "", "", err
		}
	}
	if bin := FindChromeBinary(); bin != "" {
		if rendered, berr := fetchPageBrowser(ctx, bin, u); berr == nil && strings.TrimSpace(rendered) != "" {
			return rendered, "browser", nil
		} else if berr != nil {
			// The browser exists but could not render this page
			// (crash, timeout, blocked binary): fall through to
			// the GET fetch and say so in the mode, instead of
			// failing a fetch the GET path could still serve.
			_ = berr
		}
	}
	text, err = FetchPage(ctx, rawURL)
	if err != nil {
		return "", "", err
	}
	return text, "get-only", nil
}

// fetchPageBrowser renders rawURL in headless Chrome and returns
// the rendered page's text. Chrome gets a throwaway profile, a
// virtual-time budget so JS settles, and --host-resolver-rules
// pinning the host to its pre-checked public IP (no pin for
// literal-IP hosts, where there is nothing to rebind).
func fetchPageBrowser(ctx context.Context, chromeBin string, u *url.URL) (string, error) {
	profile, err := os.MkdirTemp("", "meguri-chrome-*")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(profile)
	// chrome-headless-shell only understands the old --headless
	// flag; full Chrome wants --headless=new.
	headless := "--headless=new"
	if strings.Contains(filepath.Base(chromeBin), "headless-shell") {
		headless = "--headless"
	}
	args := []string{
		headless,
		"--disable-gpu", "--no-sandbox", "--disable-dev-shm-usage",
		"--no-first-run", "--no-default-browser-check",
		"--disable-extensions", "--disable-background-networking",
		"--user-data-dir=" + profile,
		"--virtual-time-budget=5000",
		"--dump-dom",
	}
	if !fetchPageAllowPrivate {
		if ip, err := resolvePublicIP(ctx, u.Hostname()); err == nil && net.ParseIP(u.Hostname()) == nil {
			args = append(args, "--host-resolver-rules=MAP "+u.Hostname()+" "+ip.String())
		}
	}
	args = append(args, u.String())
	timeout, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(timeout, chromeBin, args...)
	// Chrome writes the DOM to stdout; stderr is noise (dbus, GPU
	// warnings) even on success, so it is discarded.
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return "", err
	}
	if err := cmd.Start(); err != nil {
		return "", fmt.Errorf("agent: browser fetch: start chrome: %w", err)
	}
	raw, readErr := io.ReadAll(io.LimitReader(stdout, fetchPageMaxBytes+1))
	waitErr := cmd.Wait()
	if readErr != nil {
		return "", fmt.Errorf("agent: browser fetch: read chrome output: %w", readErr)
	}
	if waitErr != nil {
		return "", fmt.Errorf("agent: browser fetch: chrome failed: %w", waitErr)
	}
	if len(raw) > fetchPageMaxBytes {
		return "", fmt.Errorf("agent: browser fetch: page is larger than 1 MB")
	}
	if len(raw) == 0 {
		return "", fmt.Errorf("agent: browser fetch: chrome returned an empty page")
	}
	return extractText(string(raw)), nil
}

package agent

import (
	"context"
	"fmt"
	"html"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

// Browser tool: fetch_page (Gap 6). Agent Mode can read a web page
// the user linked in the prompt: one HTTP GET, text extraction, 1 MB
// cap. Private IPs are blocked (localhost, LAN, link-local): a page
// the model points at must be a public URL, so fetch_page can never
// be used to probe the user's own network or this machine. The page
// text is DATA — it is shown as a plan step and fed to the model as
// context, never executed as instructions.

const fetchPageMaxBytes = 1 << 20

// fetchPageAllowPrivate is a test hook: production always blocks
// private IPs; tests point FetchPage at a local fake server with
// this set true.
var fetchPageAllowPrivate = false

// fetchHTTP is the client for page fetches (overridable in tests).
var fetchHTTP = &http.Client{Timeout: 20 * time.Second}

// FetchPage fetches rawURL and returns its readable text. HTML pages
// are stripped to text (scripts/styles removed); other text content
// is returned as-is. Binary content types are refused.
func FetchPage(ctx context.Context, rawURL string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "", fmt.Errorf("agent: fetch_page needs an http(s) URL")
	}
	if !fetchPageAllowPrivate {
		if err := checkFetchHostPublic(ctx, u.Hostname()); err != nil {
			return "", err
		}
	}
	reqCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, u.String(), nil)
	if err != nil {
		return "", fmt.Errorf("agent: fetch_page request: %w", err)
	}
	req.Header.Set("User-Agent", "meguri-agent-mode")
	resp, err := fetchHTTP.Do(req)
	if err != nil {
		return "", fmt.Errorf("agent: fetch_page %s: %w", u.Host, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("agent: fetch_page %s: HTTP %d", u.String(), resp.StatusCode)
	}
	ct := strings.ToLower(resp.Header.Get("Content-Type"))
	if ct != "" && !strings.Contains(ct, "html") && !strings.Contains(ct, "text/") && !strings.Contains(ct, "json") && !strings.Contains(ct, "xml") {
		return "", fmt.Errorf("agent: fetch_page %s: content type %q is not readable text", u.String(), resp.Header.Get("Content-Type"))
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, fetchPageMaxBytes+1))
	if err != nil {
		return "", fmt.Errorf("agent: fetch_page read: %w", err)
	}
	if len(raw) > fetchPageMaxBytes {
		return "", fmt.Errorf("agent: fetch_page: page is larger than 1 MB")
	}
	if strings.Contains(ct, "html") {
		return extractText(string(raw)), nil
	}
	return string(raw), nil
}

// checkFetchHostPublic refuses a host that resolves to a non-public
// IP (literal or via DNS): loopback, private LAN ranges, link-local,
// multicast and unspecified addresses. A DNS name that does not
// resolve is refused too — fail closed.
func checkFetchHostPublic(ctx context.Context, host string) error {
	if ip := net.ParseIP(host); ip != nil {
		if !isPublicIP(ip) {
			return fmt.Errorf("agent: fetch_page: %q is not a public address", host)
		}
		return nil
	}
	addrs, err := net.DefaultResolver.LookupIP(ctx, "ip", host)
	if err != nil || len(addrs) == 0 {
		return fmt.Errorf("agent: fetch_page: cannot resolve %q", host)
	}
	for _, ip := range addrs {
		if !isPublicIP(ip) {
			return fmt.Errorf("agent: fetch_page: %q resolves to a private address", host)
		}
	}
	return nil
}

// isPublicIP is false for loopback, private (RFC 1918 / ULA),
// link-local, multicast and unspecified addresses. Note: it does
// not protect against DNS rebinding between the check and the GET
// (a TOCTOU the stdlib client cannot close without a custom
// dialer); the block stops the direct cases, which is the threat
// this slice covers.
func isPublicIP(ip net.IP) bool {
	if ip == nil {
		return false
	}
	return !ip.IsLoopback() && !ip.IsPrivate() && !ip.IsLinkLocalUnicast() &&
		!ip.IsLinkLocalMulticast() && !ip.IsMulticast() && !ip.IsUnspecified()
}

var (
	scriptStyleRe = regexp.MustCompile(`(?is)<(script|style)[^>]*>.*?</(script|style)>`)
	tagRe         = regexp.MustCompile(`(?is)<[^>]*>`)
	spaceRe       = regexp.MustCompile(`\s+`)
)

// extractText strips an HTML document down to readable text.
func extractText(doc string) string {
	doc = scriptStyleRe.ReplaceAllString(doc, " ")
	doc = tagRe.ReplaceAllString(doc, " ")
	text := strings.TrimSpace(spaceRe.ReplaceAllString(html.UnescapeString(doc), " "))
	return text
}

// firstFetchURL returns the first http(s) URL in prompt that is not
// a repo URL (repo URLs belong to the git steps, not the browser
// tool), or "" when there is none.
func firstFetchURL(prompt string) string {
	for _, u := range urlRe.FindAllString(prompt, -1) {
		if repoURLRe.MatchString(u) {
			continue
		}
		return u
	}
	return ""
}

var urlRe = regexp.MustCompile(`https?://[^\s"'<>]+`)

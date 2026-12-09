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

// Browser tool: fetch_page (Gap 6, fixed C14/D5.2). Agent Mode can
// read a web page the user linked in the prompt.
//
// fetch_page is a plain HTTP GET with text extraction and a 1 MB
// cap — it is NOT a browser. The real browser is FetchPageRendered
// (browser.go): headless Chrome via --dump-dom when a Chrome binary
// is present, falling back to this GET with the mode honestly
// reported as "get-only". Nothing in this file claims a browser
// exists; the tool description in tools.go says so explicitly.
//
// SSRF / DNS-rebinding defense (D5.2, fixed): the URL's host is
// resolved once before the request AND re-checked at dial time.
// The transport's DialContext resolves the hostname itself, rejects
// any non-public IP it would actually dial (loopback, RFC 1918,
// link-local, multicast, unspecified), and dials only the pinned
// public IP — so a DNS answer that changes between the pre-check
// and the connection (rebinding TOCTOU) cannot redirect the request
// at a private address. Redirects are re-validated the same way
// (max 5, http(s) only); a redirect to a private host aborts the
// fetch. Private IPs are blocked outright: a page the model points
// at must be a public URL, so fetch_page can never be used to probe
// the user's own network or this machine. The page text is DATA —
// it is shown as a plan step and fed to the model as context, never
// executed as instructions.

const fetchPageMaxBytes = 1 << 20

// fetchPageAllowPrivate is a test hook: production always blocks
// private IPs; tests point FetchPage at a local fake server with
// this set true.
var fetchPageAllowPrivate = false

// fetchHTTP is the client for page fetches (overridable in tests).
// Its transport pins the resolved IP at dial time (see
// pinnedFetchDialer); the plain client below is used only when the
// test hook allows private IPs.
var fetchHTTP = newFetchClient()

func newFetchClient() *http.Client {
	tr := &http.Transport{
		DialContext:           pinnedFetchDial,
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: 15 * time.Second,
	}
	return &http.Client{Timeout: 20 * time.Second, Transport: tr, CheckRedirect: fetchCheckRedirect}
}

// pinnedFetchDial resolves addr's host at dial time, refuses any
// non-public IP, and dials the first public IP it resolved —
// never the hostname itself, so the connection cannot land on a
// different (rebound) address than the one that was checked.
func pinnedFetchDial(ctx context.Context, network, addr string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	if fetchPageAllowPrivate {
		var d net.Dialer
		return d.DialContext(ctx, network, addr)
	}
	ip, err := resolvePublicIP(ctx, host)
	if err != nil {
		return nil, err
	}
	var d net.Dialer
	return d.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
}

// resolvePublicIP returns the first public IP a host resolves to,
// or an error when it resolves to nothing public. A literal IP is
// checked directly.
func resolvePublicIP(ctx context.Context, host string) (net.IP, error) {
	if ip := net.ParseIP(host); ip != nil {
		if !isPublicIP(ip) {
			return nil, fmt.Errorf("agent: fetch_page: %q is not a public address", host)
		}
		return ip, nil
	}
	addrs, err := net.DefaultResolver.LookupIP(ctx, "ip", host)
	if err != nil || len(addrs) == 0 {
		return nil, fmt.Errorf("agent: fetch_page: cannot resolve %q", host)
	}
	for _, ip := range addrs {
		if isPublicIP(ip) {
			return ip, nil
		}
	}
	return nil, fmt.Errorf("agent: fetch_page: %q resolves to a private address", host)
}

// fetchCheckRedirect validates every redirect target the same way
// as the original URL: http(s) only, at most 5 hops, and a public
// host (unless the test hook allows private IPs). A redirect to a
// private host aborts the fetch instead of following it.
func fetchCheckRedirect(req *http.Request, via []*http.Request) error {
	if len(via) >= 5 {
		return fmt.Errorf("agent: fetch_page: too many redirects")
	}
	if req.URL.Scheme != "http" && req.URL.Scheme != "https" {
		return fmt.Errorf("agent: fetch_page: redirect to non-http(s) URL %q", req.URL.String())
	}
	if fetchPageAllowPrivate {
		return nil
	}
	if _, err := resolvePublicIP(req.Context(), req.URL.Hostname()); err != nil {
		return err
	}
	return nil
}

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
// resolve is refused too — fail closed. This is the pre-check; the
// dial-time pin in pinnedFetchDial is what closes the rebinding
// TOCTOU (D5.2).
func checkFetchHostPublic(ctx context.Context, host string) error {
	if _, err := resolvePublicIP(ctx, host); err != nil {
		return err
	}
	return nil
}

// isPublicIP is false for loopback, private (RFC 1918 / ULA),
// link-local, multicast and unspecified addresses.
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

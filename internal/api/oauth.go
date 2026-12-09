// OAuth login flows for the v0.3.0 dashboard (Gap 2): the browser
// PKCE flow (start / callback / paste-callback fallback) and the
// RFC 8628 device flow (start / poll / QR), wired to
// accounts.AddOAuth so a completed login becomes a real account.
//
// Providers with a real flow (verified 2026-12-09). The ids below
// are the registry ids (what the dashboard sends): "claudecode",
// "githubmodels" and "amazonq" have no hyphen — the hyphenated
// forms are only meguri.yaml config names, never API ids.
//   - claudecode: browser PKCE, Anthropic's public Claude Code
//     client (same client the CLI uses).
//   - gemini: browser PKCE, Google, BYO OAuth client id from
//     meguri.yaml (gemini.oauth_client_id).
//   - githubmodels: device flow, BYO GitHub OAuth App client id
//     (meguri.yaml provider named "github-models",
//     github-models.oauth_client_id — the config name keeps its
//     hyphen; the registry id does not).
//   - qwen: device flow + PKCE, the qwen-code CLI's public client.
//     Qwen's free OAuth tier was discontinued 2026-04-15: the login
//     still works, but free quota is gone (honest note in the
//     start response).
//   - amazonq: device flow via AWS Builder ID SSO OIDC (client
//     registered on the fly). The SSO client credentials are NOT
//     persisted, so this login has no refresh: when the token
//     expires Meguri asks for a fresh sign-in (honest note in the
//     start response).
//
// Every other provider answers with an honest error: API-key-only
// providers say so (B09: providers without a wired flow have no
// OAuthLoginURL at all, so the UI shows no OAuth tab for them and
// the label is API Key only). OpenAI/Codex was deliberately NOT
// wired: the Codex public client (app_EMoamEEZ73f0CkXaXp7hrann)
// only allow-lists localhost:1455/auth/callback and its tokens
// target chatgpt.com/backend-api/codex, neither of which Meguri's
// generic /oauth/callback + api.openai.com backend can serve.
// Muse/Meta was not wired either: Meta publishes no public OAuth
// flow for third-party routers. The 5 wired flows are the only
// OAuth in Meguri; everything else is API Key only.
// The PKCE verifier and device code never leave the server; the
// state in the URL guards the callback against CSRF; both stores
// expire after 10 minutes (or the provider's own expiry).

package api

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/skip2/go-qrcode"

	"github.com/21xthSerenade/meguri/internal/accounts"
	"github.com/21xthSerenade/meguri/internal/db"
	"github.com/21xthSerenade/meguri/internal/oauth"
	"github.com/21xthSerenade/meguri/internal/providers"
)

// OAuthFlowConfig is the OAuth wiring serve3 installs from
// meguri.yaml + its listen address. HTTP, GitHubUserURL and
// GoogleUserinfoURL are test overrides (nil/"" means the real
// endpoints).
type OAuthFlowConfig struct {
	GoogleClientID    string
	GitHubClientID    string
	RedirectBase      string // e.g. http://localhost:8080
	HTTP              *http.Client
	GitHubUserURL     string
	GoogleUserinfoURL string
	// TokenURLs / DeviceCodeURLs override per-provider endpoints
	// (tests only: the fake OAuth server). SSOOIDCBase overrides
	// the AWS SSO OIDC portal base (tests only).
	TokenURLs      map[string]string
	DeviceCodeURLs map[string]string
	SSOOIDCBase    string
}

func (c *OAuthFlowConfig) httpClient() *http.Client {
	if c != nil && c.HTTP != nil {
		return c.HTTP
	}
	return nil
}

func (c *OAuthFlowConfig) redirectURI() string {
	base := ""
	if c != nil {
		base = strings.TrimSuffix(strings.TrimSpace(c.RedirectBase), "/")
	}
	if base == "" {
		base = "http://localhost:8080"
	}
	return base + "/oauth/callback"
}

func (c *OAuthFlowConfig) githubUserURL() string {
	if c != nil && c.GitHubUserURL != "" {
		return c.GitHubUserURL
	}
	return oauth.GitHubUserURL
}

func (c *OAuthFlowConfig) googleUserinfoURL() string {
	if c != nil && c.GoogleUserinfoURL != "" {
		return c.GoogleUserinfoURL
	}
	return oauth.GoogleUserinfoURL
}

// tokenURL resolves a provider's token endpoint: test override
// first, then the flow's real URL.
func (c *OAuthFlowConfig) tokenURL(providerID, def string) string {
	if c != nil && c.TokenURLs != nil {
		if u := c.TokenURLs[providerID]; u != "" {
			return u
		}
	}
	return def
}

// deviceCodeURL resolves a provider's device-code endpoint: test
// override first, then the flow's real URL.
func (c *OAuthFlowConfig) deviceCodeURL(providerID, def string) string {
	if c != nil && c.DeviceCodeURLs != nil {
		if u := c.DeviceCodeURLs[providerID]; u != "" {
			return u
		}
	}
	return def
}

// ssoOIDCBase resolves the AWS SSO OIDC API base: test override
// first, then the real OIDC API for the default region.
func (c *OAuthFlowConfig) ssoOIDCBase() string {
	if c != nil && strings.TrimSpace(c.SSOOIDCBase) != "" {
		return strings.TrimSuffix(strings.TrimSpace(c.SSOOIDCBase), "/")
	}
	return oauth.SSOOIDCBase(oauth.SSORegion)
}

// SetOAuthFlowConfig wires the OAuth login config after construction.
func (s *Server) SetOAuthFlowConfig(cfg *OAuthFlowConfig) { s.OAuthCfg = cfg }

// --- flow table ---

type oauthFlowKind string

const (
	oauthBrowser oauthFlowKind = "browser"
	oauthDevice  oauthFlowKind = "device"
)

// oauthFlow is one provider's login flow. clientID is a fixed public
// client id; clientIDFrom names the meguri.yaml provider whose
// oauth_client_id supplies a BYO client id ("google" or "github").
type oauthFlow struct {
	kind          oauthFlowKind
	authorizeURL  string
	tokenURL      string
	deviceCodeURL string
	clientID      string
	clientIDFrom  string
	scope         string
	pkce          bool // device flow with PKCE (Qwen)
	sso           bool // AWS SSO OIDC device flow (Amazon Q)
	refreshable   bool
	// userAgent overrides the User-Agent header on the flow's
	// OAuth requests when non-empty (Qwen's WAF blocks Go's
	// default UA; the qwen-code CLI sends undici's "node").
	userAgent string
}

func oauthFlowFor(providerID string) (*oauthFlow, bool) {
	switch providerID {
	case "claudecode":
		return &oauthFlow{kind: oauthBrowser, authorizeURL: oauth.ClaudeCodeAuthorizeURL, tokenURL: oauth.ClaudeCodeTokenURL, clientID: oauth.ClaudeCodeClientID, scope: oauth.ClaudeCodeScope, refreshable: true}, true
	case "gemini":
		return &oauthFlow{kind: oauthBrowser, authorizeURL: oauth.GoogleAuthorizeURL, tokenURL: oauth.GoogleTokenURL, clientIDFrom: "google", scope: oauth.GoogleScope, refreshable: true}, true
	case "githubmodels":
		return &oauthFlow{kind: oauthDevice, deviceCodeURL: oauth.GitHubDeviceCodeURL, tokenURL: oauth.GitHubTokenURL, clientIDFrom: "github", scope: oauth.GitHubScope, refreshable: false}, true
	case "qwen":
		return &oauthFlow{kind: oauthDevice, deviceCodeURL: oauth.QwenDeviceCodeURL, tokenURL: oauth.QwenTokenURL, clientID: oauth.QwenClientID, scope: oauth.QwenScope, pkce: true, refreshable: true, userAgent: "node"}, true
	case "amazonq":
		return &oauthFlow{kind: oauthDevice, deviceCodeURL: oauth.SSOOIDCBase(oauth.SSORegion) + "/device_authorization", tokenURL: oauth.SSOOIDCBase(oauth.SSORegion) + "/token", sso: true, refreshable: false}, true
	}
	return nil, false
}

// oauthWired reports whether a provider has a real wired OAuth flow
// (B09): the 5 flows in oauthFlowFor. The providers list exposes
// this so the UI shows an OAuth tab only where a login can actually
// start; every other provider is API Key only.
func oauthWired(providerID string) bool {
	_, ok := oauthFlowFor(providerID)
	return ok
}

// oauthClientID resolves the flow's client id: fixed public id, or
// the BYO id from the flow config. The second return is the setup
// error when a BYO id is missing.
func (s *Server) oauthClientID(f *oauthFlow) (string, error) {
	switch f.clientIDFrom {
	case "google":
		if s.OAuthCfg == nil || strings.TrimSpace(s.OAuthCfg.GoogleClientID) == "" {
			return "", fmt.Errorf("Gemini OAuth is not set up yet: add oauth_client_id to the gemini provider in meguri.yaml (register a Google OAuth client of type Desktop app, then add http://localhost:<port>/oauth/callback as an authorized redirect URI)")
		}
		return s.OAuthCfg.GoogleClientID, nil
	case "github":
		if s.OAuthCfg == nil || strings.TrimSpace(s.OAuthCfg.GitHubClientID) == "" {
			return "", fmt.Errorf("GitHub Models OAuth is not set up yet: add oauth_client_id to the github-models provider in meguri.yaml (create a GitHub OAuth App and copy its Client ID)")
		}
		return s.OAuthCfg.GitHubClientID, nil
	}
	return f.clientID, nil
}

// oauthProviderMeta returns the provider's display metadata
// best-effort: a build failure (e.g. a provider that refuses
// keyless builds) must not block a login, so the flow table is
// authoritative and metadata only supplies risk/login-URL hints.
func oauthProviderMeta(providerID string) providers.Metadata {
	reg := providers.DefaultRegistry()
	if p, err := reg.BuildFresh(providerID, providers.Config{}); err == nil {
		return p.Metadata()
	}
	return providers.Metadata{ID: providerID, Name: providerID}
}

// oauthRiskNotice is the honest warning shown before a login
// starts: the provider's own risk warning (if any) plus the
// flow-specific notes (Qwen free tier gone, no refresh).
func oauthRiskNotice(providerID string, meta providers.Metadata, f *oauthFlow) string {
	var parts []string
	if meta.RiskWarning != "" {
		parts = append(parts, meta.RiskWarning)
	}
	if providerID == "qwen" {
		parts = append(parts, "Qwen's free OAuth tier was discontinued 2026-04-15: this login still works, but free quota is gone.")
	}
	if !f.refreshable {
		parts = append(parts, "This login has no refresh token: when it expires, Meguri asks you to sign in again instead of failing silently.")
	}
	return strings.Join(parts, " ")
}

// --- in-memory flow state ---

type browserFlow struct {
	provider    string
	verifier    string
	redirectURI string
	expiresAt   time.Time
}

type deviceFlow struct {
	provider                string
	deviceCode              string
	clientID                string
	clientSecret            string
	verifier                string
	tokenURL                string
	userAgent               string
	sso                     bool // AWS SSO OIDC JSON dialect (not form-encoded)
	verificationURIComplete string
	interval                time.Duration
	expiresAt               time.Time
}

type oauthFlowStore struct {
	mu      sync.Mutex
	browser map[string]*browserFlow
	device  map[string]*deviceFlow
}

func newOAuthFlowStore() *oauthFlowStore {
	return &oauthFlowStore{browser: map[string]*browserFlow{}, device: map[string]*deviceFlow{}}
}

func (s *oauthFlowStore) sweep() {
	now := time.Now()
	for k, v := range s.browser {
		if now.After(v.expiresAt) {
			delete(s.browser, k)
		}
	}
	for k, v := range s.device {
		if now.After(v.expiresAt) {
			delete(s.device, k)
		}
	}
}

func newID(prefix string) string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return prefix + hex.EncodeToString(b[:])
}

// --- browser flow: start ---

type oauthStartRequest struct {
	Provider string `json:"provider"`
}

// handleOAuthStart begins a login and returns the URL the browser
// must open. Browser flows return authorize_url; device flows
// return the user code + verification URL (+ qr_url).
func (s *Server) handleOAuthStart(w http.ResponseWriter, r *http.Request) {
	var body oauthStartRequest
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "invalid JSON body")
		return
	}
	providerID := strings.TrimSpace(body.Provider)
	f, ok := oauthFlowFor(providerID)
	if !ok {
		meta := oauthProviderMeta(providerID)
		if meta.OAuthLoginURL != "" {
			writeError(w, http.StatusBadRequest, "oauth_not_configured", "no OAuth login is wired for "+providerID+" yet — open the provider's login page instead")
			return
		}
		writeError(w, http.StatusBadRequest, "api_key_only", providerID+" only takes an API key — add one from the provider's API key tab")
		return
	}
	meta := oauthProviderMeta(providerID)
	risk := oauthRiskNotice(providerID, meta, f)
	if f.kind == oauthBrowser {
		s.handleOAuthBrowserStart(w, r, providerID, f, meta, risk)
		return
	}
	s.handleOAuthDeviceStart(w, r, providerID, f, meta, risk)
}

func (s *Server) handleOAuthBrowserStart(w http.ResponseWriter, r *http.Request, providerID string, f *oauthFlow, meta providers.Metadata, risk string) {
	clientID, err := s.oauthClientID(f)
	if err != nil {
		writeError(w, http.StatusBadRequest, "oauth_not_configured", err.Error())
		return
	}
	pkce, err := oauth.NewPKCE()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "oauth_error", "could not start the login: "+err.Error())
		return
	}
	redirectURI := s.OAuthCfg.redirectURI()
	var authURL string
	switch providerID {
	case "claudecode":
		authURL = oauth.ClaudeCodeAuthURL(redirectURI, pkce)
	case "gemini":
		authURL = oauth.GoogleAuthURL(clientID, redirectURI, pkce)
	}
	s.oauthFlows.mu.Lock()
	s.oauthFlows.sweep()
	s.oauthFlows.browser[pkce.State] = &browserFlow{
		provider: providerID, verifier: pkce.Verifier,
		redirectURI: redirectURI, expiresAt: time.Now().Add(10 * time.Minute),
	}
	s.oauthFlows.mu.Unlock()
	writeJSON(w, http.StatusOK, map[string]any{
		"authorize_url": authURL, "state": pkce.State,
		"provider": providerID, "login_via": "browser",
		"redirect_uri": redirectURI, "risk_notice": risk,
	})
}

// --- browser flow: callback + paste fallback ---

// exchangeBrowserCallback checks the state against the pending login
// (CSRF protection), swaps the code for tokens, and stores the
// account. The state is single-use: it is deleted on first use.
func (s *Server) exchangeBrowserCallback(ctx context.Context, code, state string) (*accounts.Account, error) {
	s.oauthFlows.mu.Lock()
	pending, ok := s.oauthFlows.browser[state]
	if ok {
		delete(s.oauthFlows.browser, state)
	}
	s.oauthFlows.mu.Unlock()
	if !ok {
		return nil, fmt.Errorf("this login session is unknown or already used — start again from Add Account")
	}
	if time.Now().After(pending.expiresAt) {
		return nil, fmt.Errorf("this login expired (10 minutes) — start again from Add Account")
	}
	f, ok := oauthFlowFor(pending.provider)
	if !ok {
		return nil, fmt.Errorf("provider %q has no OAuth login", pending.provider)
	}
	clientID, err := s.oauthClientID(f)
	if err != nil {
		return nil, err
	}
	tc := &oauth.TokenClient{TokenURL: s.OAuthCfg.tokenURL(pending.provider, f.tokenURL), ClientID: clientID, HTTP: s.OAuthCfg.httpClient()}
	resp, err := tc.ExchangeCode(ctx, code, pending.verifier, pending.redirectURI)
	if err != nil {
		return nil, fmt.Errorf("token exchange failed: %w", err)
	}
	return s.completeOAuthLogin(ctx, pending.provider, resp.AccessToken, resp.RefreshToken, resp.ExpiresIn)
}

// completeOAuthLogin stores a fresh OAuth login as an account.
// The display name comes from the provider's userinfo endpoint
// where one exists (Google, GitHub); otherwise it is the
// provider's display name.
func (s *Server) completeOAuthLogin(ctx context.Context, providerID, accessToken, refreshToken string, expiresIn int) (*accounts.Account, error) {
	meta := oauthProviderMeta(providerID)
	name, email := meta.Name, ""
	switch providerID {
	case "gemini":
		if acct, err := oauth.FetchGoogleAccount(ctx, s.OAuthCfg.httpClient(), s.OAuthCfg.googleUserinfoURL(), accessToken); err == nil && acct.Email != "" {
			name, email = acct.Name, acct.Email
			if name == "" {
				name = acct.Email
			}
		} else {
			name = "Google account"
		}
	case "githubmodels":
		if acct, err := oauth.FetchGitHubAccount(ctx, s.OAuthCfg.httpClient(), s.OAuthCfg.githubUserURL(), accessToken); err == nil && acct.Login != "" {
			name = acct.Login
			email = acct.Email
			if acct.Name != "" {
				name = acct.Name
			}
		} else {
			name = "GitHub account"
		}
	case "claudecode":
		name = "Claude Code"
	case "qwen":
		name = "Qwen"
	case "amazonq":
		name = "Amazon Q (Builder ID)"
	}
	expiresAt := time.Time{}
	if expiresIn > 0 {
		expiresAt = time.Now().Add(time.Duration(expiresIn) * time.Second)
	}
	row := db.ProviderAccount{
		ID: newID("oauth-" + providerID + "-"), ProviderID: providerID,
		Name: name, Email: email,
	}
	return s.Accounts.AddOAuth(ctx, row, accessToken, refreshToken, expiresAt)
}

type oauthCallbackRequest struct {
	Provider    string `json:"provider"`
	CallbackURL string `json:"callback_url"`
	Code        string `json:"code"`
	State       string `json:"state"`
}

// handleOAuthCallback completes a login from a callback URL the
// user pasted by hand (the fallback when the browser does not return
// to localhost by itself) or from a direct code + state pair.
func (s *Server) handleOAuthCallback(w http.ResponseWriter, r *http.Request) {
	var body oauthCallbackRequest
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "invalid JSON body")
		return
	}
	code, state := strings.TrimSpace(body.Code), strings.TrimSpace(body.State)
	if body.CallbackURL != "" {
		var err error
		code, state, err = oauth.ParseCallbackURL(body.CallbackURL)
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
			return
		}
	}
	if code == "" || state == "" {
		writeError(w, http.StatusBadRequest, "invalid_request", "code and state are required (or a callback_url)")
		return
	}
	acct, err := s.exchangeBrowserCallback(r.Context(), code, state)
	if err != nil {
		writeError(w, http.StatusBadRequest, "oauth_error", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "account": accountPublic(acct)})
}

// handleOAuthCallbackPage is the browser redirect target after a
// provider login: GET /oauth/callback?code&state. It shows a plain
// success/error page — the dashboard polls /api/v3/accounts and
// updates itself.
func (s *Server) handleOAuthCallbackPage(w http.ResponseWriter, r *http.Request) {
	if errParam := r.URL.Query().Get("error"); errParam != "" {
		s.writeOAuthCallbackPage(w, false, "The login was not completed", "The provider said: "+errParam+". Close this tab and try again from Add Account.")
		return
	}
	code := r.URL.Query().Get("code")
	state := r.URL.Query().Get("state")
	if code == "" || state == "" {
		s.writeOAuthCallbackPage(w, false, "Nothing to connect", "This page needs a code and state from the provider. Close this tab and start again from Add Account.")
		return
	}
	acct, err := s.exchangeBrowserCallback(r.Context(), code, state)
	if err != nil {
		s.writeOAuthCallbackPage(w, false, "Could not finish the login", err.Error())
		return
	}
	s.writeOAuthCallbackPage(w, true, "Connected to "+acct.ProviderID, "Signed in as "+accountDisplayName(acct)+". You can close this tab — Meguri will now show the account on the dashboard.")
}

func (s *Server) writeOAuthCallbackPage(w http.ResponseWriter, ok bool, title, body string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	mark, color := "✓", "#7bc96f"
	if !ok {
		mark, color = "✕", "#e06c75"
		w.WriteHeader(http.StatusBadRequest)
	}
	fmt.Fprintf(w, `<!DOCTYPE html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1">
<title>Meguri — %s</title>
<style>body{font-family:system-ui,sans-serif;background:#0f1115;color:#e8e8e8;display:flex;min-height:100vh;align-items:center;justify-content:center;margin:0;padding:24px}
main{max-width:480px;text-align:center}.mark{font-size:48px;color:%s}
h1{font-size:22px;margin:12px 0 8px}p{color:#9aa0a6;line-height:1.5}</style></head>
<body><main><div class="mark">%s</div><h1>%s</h1><p>%s</p></main></body></html>`,
		title, color, mark, title, body)
}

// OAuthCallbackHandler returns the GET /oauth/callback handler for
// serve3's root mux, loopback-enforced (it creates an account).
func (s *Server) OAuthCallbackHandler() http.Handler {
	return s.localhostOnly(http.HandlerFunc(s.handleOAuthCallbackPage), s.Logger)
}

// --- device flow: start / poll / QR ---

func (s *Server) handleOAuthDeviceStart(w http.ResponseWriter, r *http.Request, providerID string, f *oauthFlow, meta providers.Metadata, risk string) {
	ctx := r.Context()
	client := s.OAuthCfg.httpClient()
	deviceCodeURL, tokenURL := f.deviceCodeURL, f.tokenURL
	if f.sso {
		// AWS SSO OIDC endpoints live under the portal base.
		deviceCodeURL = s.OAuthCfg.ssoOIDCBase() + "/device_authorization"
		tokenURL = s.OAuthCfg.ssoOIDCBase() + "/token"
	}
	deviceCodeURL = s.OAuthCfg.deviceCodeURL(providerID, deviceCodeURL)
	tokenURL = s.OAuthCfg.tokenURL(providerID, tokenURL)
	var clientID, clientSecret string
	if f.sso {
		// AWS SSO OIDC: register a public client first; its
		// credentials live only in this session and are never
		// persisted (so this login cannot refresh — see risk).
		id, secret, err := oauth.RegisterSSOClient(ctx, client, s.OAuthCfg.ssoOIDCBase(), oauth.SSOClientName)
		if err != nil {
			writeError(w, http.StatusBadGateway, "oauth_error", "could not register an SSO client: "+err.Error())
			return
		}
		clientID, clientSecret = id, secret
	} else {
		var err error
		clientID, err = s.oauthClientID(f)
		if err != nil {
			writeError(w, http.StatusBadRequest, "oauth_not_configured", err.Error())
			return
		}
	}
	form := url.Values{"client_id": {clientID}}
	var verifier string
	switch {
	case f.sso:
		// The SSO OIDC API is rest-json, not form-encoded (see
		// oauth.RequestSSODeviceCode); the form below is unused.
	case f.pkce:
		pkce, err := oauth.NewPKCE()
		if err != nil {
			writeError(w, http.StatusInternalServerError, "oauth_error", "could not start the login: "+err.Error())
			return
		}
		verifier = pkce.Verifier
		form.Set("code_challenge", pkce.Challenge)
		form.Set("code_challenge_method", "S256")
		form.Set("scope", f.scope)
	default:
		form.Set("scope", f.scope)
	}
	var dc oauth.DeviceCodeResponse
	var err error
	if f.sso {
		dc, err = oauth.RequestSSODeviceCode(ctx, client, s.OAuthCfg.ssoOIDCBase(), clientID, clientSecret, oauth.SSOStartURL)
	} else {
		dc, err = oauth.RequestDeviceCode(ctx, client, deviceCodeURL, form, f.userAgent)
	}
	if err != nil {
		writeError(w, http.StatusBadGateway, "oauth_error", "device code request failed: "+err.Error())
		return
	}
	interval := time.Duration(dc.Interval) * time.Second
	if interval <= 0 {
		interval = 5 * time.Second
	}
	expiresIn := dc.ExpiresIn
	if expiresIn <= 0 {
		expiresIn = 600
	}
	verifyURL := dc.VerificationURIComplete
	if verifyURL == "" {
		verifyURL = dc.VerificationURI
	}
	sessionID := newID("oauth-device-")
	s.oauthFlows.mu.Lock()
	s.oauthFlows.sweep()
	s.oauthFlows.device[sessionID] = &deviceFlow{
		provider: providerID, deviceCode: dc.DeviceCode,
		clientID: clientID, clientSecret: clientSecret,
		verifier: verifier, tokenURL: tokenURL, userAgent: f.userAgent, sso: f.sso,
		verificationURIComplete: verifyURL,
		interval:                interval, expiresAt: time.Now().Add(time.Duration(expiresIn) * time.Second),
	}
	s.oauthFlows.mu.Unlock()
	writeJSON(w, http.StatusOK, map[string]any{
		"session_id": sessionID, "provider": providerID, "login_via": "device",
		"user_code": dc.UserCode, "verification_uri": dc.VerificationURI,
		"verification_uri_complete": verifyURL,
		"expires_in":                expiresIn, "interval_seconds": int(interval / time.Second),
		"qr_url":      "/api/v3/oauth/device/qr?session=" + sessionID,
		"risk_notice": risk,
	})
}

type oauthDevicePollRequest struct {
	SessionID string `json:"session_id"`
}

// handleOAuthDevicePoll polls once for a device login: pending while
// the user has not authorized, complete (with the new account) when
// they have, expired (410) when the code died. The dashboard polls
// at the interval the start response gave.
func (s *Server) handleOAuthDevicePoll(w http.ResponseWriter, r *http.Request) {
	var body oauthDevicePollRequest
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "invalid JSON body")
		return
	}
	sessionID := strings.TrimSpace(body.SessionID)
	s.oauthFlows.mu.Lock()
	df, ok := s.oauthFlows.device[sessionID]
	if ok {
		delete(s.oauthFlows.device, sessionID)
	}
	s.oauthFlows.mu.Unlock()
	if !ok {
		writeError(w, http.StatusNotFound, "not_found", "this login session is unknown or already used — start again from Add Account")
		return
	}
	if time.Now().After(df.expiresAt) {
		writeJSON(w, http.StatusGone, map[string]any{"status": "expired", "error": "the device code expired — start again from Add Account"})
		return
	}
	tc := &oauth.TokenClient{TokenURL: df.tokenURL, ClientID: df.clientID, ClientSecret: df.clientSecret, HTTP: s.OAuthCfg.httpClient(), UserAgent: df.userAgent}
	var resp oauth.TokenResponse
	var err error
	if df.sso {
		resp, err = tc.ExchangeSSODeviceCode(r.Context(), df.deviceCode)
	} else {
		resp, err = tc.ExchangeDeviceCode(r.Context(), df.deviceCode, df.verifier, df.clientSecret)
	}
	switch {
	case err == nil:
		acct, err := s.completeOAuthLogin(r.Context(), df.provider, resp.AccessToken, resp.RefreshToken, resp.ExpiresIn)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "oauth_error", "login succeeded but the account could not be stored: "+err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"status": "complete", "account": accountPublic(acct)})
	case oauth.IsAuthorizationPending(err) || oauth.IsSlowDown(err):
		// Not authorized yet (or polling too fast): keep the
		// session alive and let the dashboard poll again.
		s.oauthFlows.mu.Lock()
		s.oauthFlows.device[sessionID] = df
		s.oauthFlows.mu.Unlock()
		writeJSON(w, http.StatusOK, map[string]any{"status": "pending", "interval_seconds": int(df.interval / time.Second)})
	case oauth.IsDeviceExpired(err):
		writeJSON(w, http.StatusGone, map[string]any{"status": "expired", "error": "the device code expired or was denied — start again from Add Account"})
	default:
		// A transient provider error: keep the session alive so
		// the next poll can still succeed.
		s.oauthFlows.mu.Lock()
		s.oauthFlows.device[sessionID] = df
		s.oauthFlows.mu.Unlock()
		writeError(w, http.StatusBadGateway, "oauth_error", "token exchange failed: "+err.Error())
	}
}

// handleOAuthDeviceQR renders the device flow's verification URL as
// a PNG QR code (same pattern as the pairing QR), so the user can
// scan it with their phone instead of typing the code.
func (s *Server) handleOAuthDeviceQR(w http.ResponseWriter, r *http.Request) {
	sessionID := strings.TrimSpace(r.URL.Query().Get("session"))
	s.oauthFlows.mu.Lock()
	df, ok := s.oauthFlows.device[sessionID]
	s.oauthFlows.mu.Unlock()
	if !ok {
		writeError(w, http.StatusNotFound, "not_found", "unknown login session")
		return
	}
	// The QR must not consume the session: the poll handler takes
	// the session only when a poll arrives, so looking it up here
	// leaves the entry in place.
	png, err := qrcode.Encode(df.verificationURIComplete, qrcode.Medium, 256)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "oauth_error", "could not render the QR code: "+err.Error())
		return
	}
	w.Header().Set("Content-Type", "image/png")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(png)
}

// --- shared helpers ---

// accountPublic is the dashboard account shape (same fields as
// /api/v3/accounts), without tokens.
func accountPublic(a *accounts.Account) map[string]any {
	if a == nil {
		return map[string]any{}
	}
	health := string(providers.HealthNotConnected)
	if a.Provider != nil {
		health = string(a.Provider.Health())
	}
	return map[string]any{
		"id": a.ID, "provider_id": a.ProviderID, "name": a.Name,
		"email": a.Email, "nickname": a.Nickname,
		"auth": a.AuthKind, "enabled": a.Enabled, "health": health,
	}
}

func accountDisplayName(a *accounts.Account) string {
	if a == nil {
		return ""
	}
	if a.Name != "" {
		return a.Name
	}
	if a.Email != "" {
		return a.Email
	}
	return a.ID
}

// OAuth login flows for the v0.3.0 dashboard (Gap 2): the browser
// PKCE flow (start / callback / paste-callback fallback) and the
// RFC 8628 device flow (start / poll / QR), wired to
// accounts.AddOAuth so a completed login becomes a real account.
//
// Providers with a real flow (verified 2026-12-09/10). The ids below
// are the registry ids (what the dashboard sends): "claudecode",
// "githubmodels" and "amazonq" have no hyphen — the hyphenated
// forms are only meguri.yaml config names, never API ids.
//   - claudecode: browser PKCE, Anthropic's public Claude Code
//     client (same client the CLI uses).
//   - gemini: browser PKCE, Google, BYO OAuth client id from
//     meguri.yaml (gemini.oauth_client_id) OR from the dashboard
//     (Add Account > OAuth > Google OAuth setup, stored encrypted
//     in SQLite — no yaml edit needed). The token is for the
//     public Gemini API (generativelanguage.googleapis.com), which
//     is what Meguri's gemini provider calls. The Gemini CLI's own
//     public client is deliberately NOT used: its tokens entitle
//     only the Cloud Code Assist API, and wiring it in would log
//     in fine and then 403 on every chat (see internal/oauth).
//   - githubmodels: device flow, BYO GitHub OAuth App client id
//     (meguri.yaml provider named "github-models", or the
//     dashboard GitHub OAuth setup).
//   - qwen: device flow + PKCE, the qwen-code CLI's public client.
//     Qwen's free OAuth tier was discontinued 2026-04-15: the login
//     still works, but free quota is gone (honest note in the
//     start response).
//   - amazonq: device flow via AWS Builder ID SSO OIDC (client
//     registered on the fly). The SSO client credentials are NOT
//     persisted, so this login has no refresh: when the token
//     expires Meguri asks for a fresh sign-in (honest note in the
//     start response).
//   - muse: device flow via Meta (auth.meta.com, public client
//     1031625952748946, live-probed 2026-12-10), then the identity
//     token mints a ~24h LLM|... chat key from
//     api.meta.ai/muse-code/key. Refresh = mint again with the
//     stored identity token; a rejected mint means sign in again.
//     Unofficial and undocumented (Risk Notice on the provider and
//     at login start); use a spare Meta account.
//   - openrouter: browser PKCE, the documented official flow (no
//     client registration, no secret). The callback carries only
//     ?code= (no state), so the pending login is keyed by provider
//     instead of state; the exchange returns a long-lived API key,
//     stored as an API-key account (nothing to refresh).
//
// Every other provider answers with an honest error: API-key-only
// providers say so (B09: providers without a wired flow have no
// OAuthLoginURL at all, so the UI shows no OAuth tab for them and
// the label is API Key only). OpenAI/Codex was deliberately NOT
// wired: the Codex public client (app_EMoamEEZ73f0CkXaXp7hrann)
// only allow-lists localhost:1455/auth/callback and its tokens
// target chatgpt.com/backend-api/codex, neither of which Meguri's
// generic /oauth/callback + api.openai.com backend can serve.
// Antigravity is disabled by design (Google ToS / ban risk) and
// is never wired. The 7 wired flows are the only OAuth in Meguri;
// everything else is API Key only.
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
	GoogleClientID     string
	GoogleClientSecret string
	GitHubClientID     string
	RedirectBase       string // e.g. http://localhost:8080
	HTTP               *http.Client
	GitHubUserURL      string
	GoogleUserinfoURL  string
	// TokenURLs / DeviceCodeURLs override per-provider endpoints
	// (tests only: the fake OAuth server). SSOOIDCBase overrides
	// the AWS SSO OIDC portal base (tests only). MuseKeyURL
	// overrides the Meta key-mint endpoint (tests only).
	TokenURLs      map[string]string
	DeviceCodeURLs map[string]string
	SSOOIDCBase    string
	MuseKeyURL     string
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

// museKeyURL resolves the Meta key-mint endpoint: test override
// first, then the real muse-code key endpoint.
func (c *OAuthFlowConfig) museKeyURL() string {
	if c != nil && strings.TrimSpace(c.MuseKeyURL) != "" {
		return strings.TrimSpace(c.MuseKeyURL)
	}
	return oauth.MetaKeyURL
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
// keyExchange means the token exchange returns a long-lived API key
// instead of OAuth tokens (OpenRouter): the account is stored as an
// API-key account, and the callback carries no state, so the pending
// login is keyed by provider instead of state.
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
	keyExchange   bool // browser flow whose exchange yields an API key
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
	case "muse":
		return &oauthFlow{kind: oauthDevice, deviceCodeURL: oauth.MetaDeviceCodeURL, tokenURL: oauth.MetaDeviceTokenURL, clientID: oauth.MetaClientID, refreshable: false}, true
	case "openrouter":
		return &oauthFlow{kind: oauthBrowser, authorizeURL: oauth.OpenRouterAuthorizeURL, tokenURL: oauth.OpenRouterKeysURL, refreshable: false, keyExchange: true}, true
	}
	return nil, false
}

// oauthWired reports whether a provider has a real wired OAuth flow
// (B09): the 7 flows in oauthFlowFor. The providers list exposes
// this so the UI shows an OAuth tab only where a login can actually
// start; every other provider is API Key only.
func oauthWired(providerID string) bool {
	_, ok := oauthFlowFor(providerID)
	return ok
}

// oauthClientID resolves the flow's client id: fixed public id, or
// the BYO id from meguri.yaml (OAuthCfg) or from the dashboard
// setup stored in SQLite (accounts service). The second return is
// the setup error when a BYO id is missing — written as steps the
// user can actually follow (dashboard setup first, yaml second),
// not a bare "not configured".
func (s *Server) oauthClientID(ctx context.Context, f *oauthFlow) (string, error) {
	switch f.clientIDFrom {
	case "google":
		if s.OAuthCfg != nil && strings.TrimSpace(s.OAuthCfg.GoogleClientID) != "" {
			return s.OAuthCfg.GoogleClientID, nil
		}
		if cfg, err := s.Accounts.GetOAuthClientConfig(ctx, "gemini"); err == nil && cfg.Configured {
			return cfg.ClientID, nil
		}
		return "", fmt.Errorf("Gemini OAuth is not set up yet. Set it up in Add Account > OAuth > Google OAuth setup (no meguri.yaml edit needed): 1) in Google Cloud Console, create a project and enable the Generative Language API; 2) create an OAuth client of type Desktop app and add %s as an authorized redirect URI; 3) paste the client ID (and secret) in the setup form. Or add oauth_client_id to the gemini provider in meguri.yaml", s.OAuthCfg.redirectURI())
	case "github":
		if s.OAuthCfg != nil && strings.TrimSpace(s.OAuthCfg.GitHubClientID) != "" {
			return s.OAuthCfg.GitHubClientID, nil
		}
		if cfg, err := s.Accounts.GetOAuthClientConfig(ctx, "githubmodels"); err == nil && cfg.Configured {
			return cfg.ClientID, nil
		}
		return "", fmt.Errorf("GitHub Models OAuth is not set up yet. Set it up in Add Account > OAuth > GitHub OAuth setup (no meguri.yaml edit needed): create a GitHub OAuth App, copy its Client ID, and paste it in the setup form. Or add oauth_client_id to the github-models provider in meguri.yaml")
	}
	return f.clientID, nil
}

// oauthClientSecret resolves a BYO client secret the same way:
// yaml first, then the encrypted dashboard setup. "" means the
// flow exchanges with PKCE alone (public clients).
func (s *Server) oauthClientSecret(ctx context.Context, f *oauthFlow) string {
	switch f.clientIDFrom {
	case "google":
		if s.OAuthCfg != nil && strings.TrimSpace(s.OAuthCfg.GoogleClientSecret) != "" {
			return s.OAuthCfg.GoogleClientSecret
		}
		if secret, err := s.Accounts.OAuthClientSecret(ctx, "gemini"); err == nil {
			return secret
		}
	}
	return ""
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
	if providerID == "muse" {
		parts = append(parts, "Meguri mints a fresh key automatically while your Meta sign-in lasts, and asks you to sign in again when it stops working.")
	}
	if providerID == "openrouter" {
		parts = append(parts, "This login creates a long-lived OpenRouter API key on your account; revoke it in the OpenRouter dashboard any time. There is no token to refresh.")
	}
	if !f.refreshable && providerID != "muse" && providerID != "openrouter" {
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
	mintKey                 bool // Muse: mint a chat key from the identity token
	verificationURIComplete string
	interval                time.Duration
	expiresAt               time.Time
}

type oauthFlowStore struct {
	mu      sync.Mutex
	browser map[string]*browserFlow
	// browserByProvider keys a pending browser login by provider
	// id, for flows whose callback carries no state (OpenRouter
	// returns only ?code=): the GET /oauth/callback handler and
	// the paste-code path look the login up here.
	browserByProvider map[string]string
	device            map[string]*deviceFlow
}

func newOAuthFlowStore() *oauthFlowStore {
	return &oauthFlowStore{browser: map[string]*browserFlow{}, browserByProvider: map[string]string{}, device: map[string]*deviceFlow{}}
}

func (s *oauthFlowStore) sweep() {
	now := time.Now()
	for k, v := range s.browser {
		if now.After(v.expiresAt) {
			delete(s.browser, k)
		}
	}
	for p, state := range s.browserByProvider {
		if _, ok := s.browser[state]; !ok {
			delete(s.browserByProvider, p)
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
		if meta.Disabled {
			writeError(w, http.StatusBadRequest, "provider_disabled", providerID+" is disabled: "+meta.DisabledReason)
			return
		}
		if meta.OAuthLoginURL != "" {
			writeError(w, http.StatusBadRequest, "oauth_not_configured", "no OAuth login is wired for "+providerID+" yet — the provider's login page is shown on its detail page, but Meguri cannot complete a login from it; use an API key instead")
			return
		}
		msg := providerID + " only takes an API key — add one from the provider's API key tab"
		switch providerID {
		case "openai":
			msg = "OpenAI only takes an API key. The Codex (ChatGPT) login is deliberately not wired: its public client only allows the localhost:1455 callback and its tokens target chatgpt.com/backend-api/codex, not Meguri"
		case "groq":
			msg = "Groq only takes an API key — Groq has no OAuth login for routers"
		}
		writeError(w, http.StatusBadRequest, "api_key_only", msg)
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
	clientID, err := s.oauthClientID(r.Context(), f)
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
	case "openrouter":
		authURL = oauth.OpenRouterAuthURL(redirectURI, pkce)
	}
	s.oauthFlows.mu.Lock()
	s.oauthFlows.sweep()
	s.oauthFlows.browser[pkce.State] = &browserFlow{
		provider: providerID, verifier: pkce.Verifier,
		redirectURI: redirectURI, expiresAt: time.Now().Add(10 * time.Minute),
	}
	if f.keyExchange {
		// OpenRouter's callback carries no state, so the pending
		// login is also keyed by provider id.
		s.oauthFlows.browserByProvider[providerID] = pkce.State
	}
	s.oauthFlows.mu.Unlock()
	resp := map[string]any{
		"authorize_url": authURL, "state": pkce.State,
		"provider": providerID, "login_via": "browser",
		"redirect_uri": redirectURI, "risk_notice": risk,
	}
	if f.keyExchange {
		// The authorize page shows the code on screen when no
		// callback is used; the dashboard offers the paste-code
		// box for it (the callback URL is still sent, so a normal
		// redirect back works too).
		resp["paste_code"] = true
	}
	writeJSON(w, http.StatusOK, resp)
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
		if f, ok := oauthFlowFor(pending.provider); ok && f.keyExchange {
			delete(s.oauthFlows.browserByProvider, pending.provider)
		}
	}
	s.oauthFlows.mu.Unlock()
	if !ok {
		return nil, fmt.Errorf("this login session is unknown or already used — start again from Add Account")
	}
	return s.exchangePendingBrowser(ctx, pending, code)
}

// exchangeBrowserCallbackByProvider completes a login for a flow
// whose callback carries no state (OpenRouter returns only
// ?code=): the pending login is looked up by provider id instead.
// The pending login is single-use, like the state-keyed one.
func (s *Server) exchangeBrowserCallbackByProvider(ctx context.Context, providerID, code string) (*accounts.Account, error) {
	f, ok := oauthFlowFor(providerID)
	if !ok || !f.keyExchange {
		return nil, fmt.Errorf("provider %q has no stateless OAuth login — start again from Add Account", providerID)
	}
	s.oauthFlows.mu.Lock()
	state, ok := s.oauthFlows.browserByProvider[providerID]
	var pending *browserFlow
	if ok {
		pending, ok = s.oauthFlows.browser[state]
		if ok {
			delete(s.oauthFlows.browser, state)
			delete(s.oauthFlows.browserByProvider, providerID)
		}
	}
	s.oauthFlows.mu.Unlock()
	if !ok || pending == nil {
		return nil, fmt.Errorf("this login session is unknown or already used — start again from Add Account")
	}
	return s.exchangePendingBrowser(ctx, pending, code)
}

// exchangePendingBrowser swaps one pending browser login's code for
// its credential and stores the account. Key-exchange flows
// (OpenRouter) get an API key, stored as an API-key account; every
// other browser flow gets OAuth tokens.
func (s *Server) exchangePendingBrowser(ctx context.Context, pending *browserFlow, code string) (*accounts.Account, error) {
	if time.Now().After(pending.expiresAt) {
		return nil, fmt.Errorf("this login expired (10 minutes) — start again from Add Account")
	}
	f, ok := oauthFlowFor(pending.provider)
	if !ok {
		return nil, fmt.Errorf("provider %q has no OAuth login", pending.provider)
	}
	if f.keyExchange {
		key, err := oauth.ExchangeOpenRouterCode(ctx, s.OAuthCfg.httpClient(), s.OAuthCfg.tokenURL(pending.provider, f.tokenURL), code, pending.verifier)
		if err != nil {
			return nil, fmt.Errorf("openrouter key exchange failed: %w", err)
		}
		row := db.ProviderAccount{
			ID: newID("oauth-" + pending.provider + "-"), ProviderID: pending.provider,
			Name: "OpenRouter",
		}
		return s.Accounts.Add(ctx, row, key)
	}
	clientID, err := s.oauthClientID(ctx, f)
	if err != nil {
		return nil, err
	}
	tc := &oauth.TokenClient{TokenURL: s.OAuthCfg.tokenURL(pending.provider, f.tokenURL), ClientID: clientID, ClientSecret: s.oauthClientSecret(ctx, f), HTTP: s.OAuthCfg.httpClient()}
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
	case "muse":
		name = "Muse AI (Meta Account)"
	case "openrouter":
		name = "OpenRouter"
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

// completeMuseLogin finishes a Muse device login: the identity
// token mints the LLM|... chat key, which becomes the stored access
// token (valid ~24h, treated as 23h), while the identity token is
// stored as the refresh token so the auto-refresh can mint again.
// A rejected mint means the Meta sign-in itself is dead.
func (s *Server) completeMuseLogin(ctx context.Context, identityToken string) (*accounts.Account, error) {
	key, err := oauth.MintMuseKey(ctx, s.OAuthCfg.httpClient(), s.OAuthCfg.museKeyURL(), identityToken)
	if err != nil {
		return nil, err
	}
	row := db.ProviderAccount{
		ID: newID("oauth-muse-"), ProviderID: "muse",
		Name: "Muse AI (Meta Account)",
	}
	return s.Accounts.AddOAuth(ctx, row, key, identityToken, time.Now().Add(oauth.MuseMintedKeyLifetime))
}

// --- BYO OAuth client setup (dashboard, no meguri.yaml edit) ---

type oauthSetupRequest struct {
	Provider     string `json:"provider"`
	ClientID     string `json:"client_id"`
	ClientSecret string `json:"client_secret"`
}

// handleOAuthSetup stores a bring-your-own OAuth client (Gemini,
// GitHub Models) from the dashboard: the client id in the clear
// (it is public), the secret encrypted with the device key. It
// also updates the in-memory flow config so the next login start
// uses it without a restart.
func (s *Server) handleOAuthSetup(w http.ResponseWriter, r *http.Request) {
	var body oauthSetupRequest
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "invalid JSON body")
		return
	}
	providerID := strings.TrimSpace(body.Provider)
	if !accounts.BYOAuthProviders[providerID] {
		writeError(w, http.StatusBadRequest, "invalid_request", "provider "+providerID+" does not take a bring-your-own OAuth client")
		return
	}
	if strings.TrimSpace(body.ClientID) == "" {
		writeError(w, http.StatusBadRequest, "invalid_request", "client_id is required")
		return
	}
	if err := s.Accounts.SetOAuthClientConfig(r.Context(), providerID, body.ClientID, body.ClientSecret); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	if s.OAuthCfg == nil {
		s.OAuthCfg = &OAuthFlowConfig{}
	}
	switch providerID {
	case "gemini":
		s.OAuthCfg.GoogleClientID = strings.TrimSpace(body.ClientID)
		s.OAuthCfg.GoogleClientSecret = body.ClientSecret
	case "githubmodels":
		s.OAuthCfg.GitHubClientID = strings.TrimSpace(body.ClientID)
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "provider": providerID, "configured": true})
}

// handleOAuthSetupGet reports whether a BYO OAuth client is stored
// for a provider (and its public client id). The secret is never
// returned.
func (s *Server) handleOAuthSetupGet(w http.ResponseWriter, r *http.Request) {
	providerID := strings.TrimSpace(r.URL.Query().Get("provider"))
	if !accounts.BYOAuthProviders[providerID] {
		writeError(w, http.StatusBadRequest, "invalid_request", "provider "+providerID+" does not take a bring-your-own OAuth client")
		return
	}
	cfg, err := s.Accounts.GetOAuthClientConfig(r.Context(), providerID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"provider": providerID, "configured": cfg.Configured, "client_id": cfg.ClientID})
}

type oauthCallbackRequest struct {
	Provider    string `json:"provider"`
	CallbackURL string `json:"callback_url"`
	Code        string `json:"code"`
	State       string `json:"state"`
}

// handleOAuthCallback completes a login from a callback URL the
// user pasted by hand (the fallback when the browser does not return
// to localhost by itself), from a direct code + state pair, or from
// a bare code + provider for flows whose callback carries no state
// (OpenRouter: paste the code the authorize page shows).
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
			// Stateless callbacks (OpenRouter) carry only ?code=.
			if c, err2 := oauth.ParseCallbackCode(body.CallbackURL); err2 == nil {
				code, state = c, ""
			} else {
				writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
				return
			}
		}
	}
	if code == "" {
		writeError(w, http.StatusBadRequest, "invalid_request", "code is required (or a callback_url)")
		return
	}
	var acct *accounts.Account
	var err error
	if state == "" {
		// Stateless flow (OpenRouter): the provider names the
		// pending login instead of a state.
		acct, err = s.exchangeBrowserCallbackByProvider(r.Context(), strings.TrimSpace(body.Provider), code)
	} else {
		acct, err = s.exchangeBrowserCallback(r.Context(), code, state)
	}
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
	if code == "" {
		s.writeOAuthCallbackPage(w, false, "Nothing to connect", "This page needs a code from the provider. Close this tab and start again from Add Account.")
		return
	}
	var acct *accounts.Account
	var err error
	if state == "" {
		// Stateless callback (OpenRouter returns only ?code=).
		acct, err = s.exchangeBrowserCallbackByProvider(r.Context(), "openrouter", code)
	} else {
		acct, err = s.exchangeBrowserCallback(r.Context(), code, state)
	}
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
		clientID, err = s.oauthClientID(ctx, f)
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
		// No scope for flows that define none (Meta's device
		// endpoint takes only client_id — an empty scope param
		// is not sent).
		if f.scope != "" {
			form.Set("scope", f.scope)
		}
	}
	var dc oauth.DeviceCodeResponse
	var err error
	if f.sso {
		dc, err = oauth.RequestSSODeviceCode(ctx, client, s.OAuthCfg.ssoOIDCBase(), clientID, clientSecret, oauth.SSOStartURL)
	} else {
		dc, err = oauth.RequestDeviceCode(ctx, client, deviceCodeURL, form, f.userAgent)
	}
	if err != nil {
		// GitHub answers 404 when the OAuth App client id does
		// not exist: name the fix instead of echoing the bare
		// upstream body (a mistyped id in the setup form).
		if providerID == "githubmodels" && strings.Contains(err.Error(), "HTTP 404") {
			writeError(w, http.StatusBadGateway, "oauth_error", "GitHub rejected the OAuth App client id (HTTP 404). Check the client id saved in Add Account > OAuth > GitHub OAuth setup — it must be the Client ID of a GitHub OAuth App you created.")
			return
		}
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
		mintKey:                 providerID == "muse",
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
		var acct *accounts.Account
		if df.mintKey {
			// Muse: the device flow returns an identity token,
			// not a chat credential — mint the LLM|... key now
			// and store the identity token as the refresh token
			// (refresh-mint reuses it until Meta rejects it).
			acct, err = s.completeMuseLogin(r.Context(), resp.AccessToken)
			if err != nil {
				if oauth.IsInvalidGrant(err) {
					writeError(w, http.StatusBadRequest, "oauth_error", "Meta rejected the sign-in while minting the chat key — sign in again from Add Account")
					return
				}
				writeError(w, http.StatusBadGateway, "oauth_error", "login succeeded but the chat key could not be minted: "+err.Error())
				return
			}
		} else {
			acct, err = s.completeOAuthLogin(r.Context(), df.provider, resp.AccessToken, resp.RefreshToken, resp.ExpiresIn)
			if err != nil {
				writeError(w, http.StatusInternalServerError, "oauth_error", "login succeeded but the account could not be stored: "+err.Error())
				return
			}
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

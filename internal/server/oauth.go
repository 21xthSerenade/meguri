package server

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/21xthSerenade/meguri/internal/config"
	"github.com/21xthSerenade/meguri/internal/oauth"
	"github.com/21xthSerenade/meguri/internal/provider"
)

// OAuth handlers (v0.2.1): the "Connections" login flows for Claude Code
// and Gemini. The browser goes to the provider, logs in, and comes back
// to /callback on this server (or the user pastes the callback URL by
// hand). Tokens live only in the oauth store — never in the config, the
// logs, or the dashboard responses.

// pendingLogin is one login attempt waiting for its callback. The
// verifier never leaves the server; the state in the URL guards the
// callback against CSRF.
type pendingLogin struct {
	provider    string
	verifier    string
	redirectURI string
	expiresAt   time.Time
}

// oauthProviders are the providers a user can log into.
var oauthProviders = []string{"claude-code", "gemini"}

// SetOAuth wires the token store in. reload is called after a
// connection is added, removed, or its model list changes, so the
// router is rebuilt with the new providers. Either may be nil (OAuth
// endpoints then answer 503) — the tests use a nil reload.
func (s *Server) SetOAuth(store *oauth.Store, reload func() error) {
	s.oauthMu.Lock()
	defer s.oauthMu.Unlock()
	s.oauthStore = store
	s.oauthReload = reload
}

// callbackURL is the redirect_uri for OAuth logins: the dashboard's own
// host, /callback. The server is local, so localhost is always right.
func (s *Server) callbackURL() string {
	s.cfgMu.Lock()
	listen := s.cfg.Listen
	s.cfgMu.Unlock()
	_, port, err := net.SplitHostPort(listen)
	if err != nil || port == "" {
		port = "8080"
	}
	return "http://localhost:" + port + "/callback"
}

// tokenClientFor builds the token client for a provider's login flow.
func (s *Server) tokenClientFor(providerName string) (*oauth.TokenClient, error) {
	var tc *oauth.TokenClient
	switch providerName {
	case "claude-code":
		tc = &oauth.TokenClient{
			TokenURL: oauth.ClaudeCodeTokenURL,
			ClientID: oauth.ClaudeCodeClientID,
		}
	case "gemini":
		s.cfgMu.Lock()
		defer s.cfgMu.Unlock()
		pc := s.cfg.ProviderByName("gemini")
		if pc == nil || strings.TrimSpace(pc.OAuthClientID) == "" {
			return nil, fmt.Errorf("Gemini OAuth is not set up yet: add oauth_client_id to the gemini provider in meguri.yaml (see README — registering a Google OAuth client needs your Google account)")
		}
		tc = &oauth.TokenClient{
			TokenURL: oauth.GoogleTokenURL,
			ClientID: pc.OAuthClientID,
		}
	default:
		return nil, fmt.Errorf("provider %q has no OAuth login", providerName)
	}
	if s.tokenURLs != nil {
		if u, ok := s.tokenURLs[providerName]; ok {
			tc.TokenURL = u
		}
	}
	return tc, nil
}

type oauthStartRequest struct {
	Provider string `json:"provider"`
}

// handleOAuthStart begins a login: it returns the provider's authorize
// URL for the browser to open. The PKCE verifier and state are kept in
// memory (10-minute expiry) until the callback arrives.
func (s *Server) handleOAuthStart(w http.ResponseWriter, r *http.Request) {
	store, reload := s.oauth()
	if store == nil {
		writeError(w, http.StatusServiceUnavailable, "oauth_unavailable", "OAuth is not configured on this server")
		return
	}
	_ = reload
	var body oauthStartRequest
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "invalid JSON body")
		return
	}
	providerName := strings.TrimSpace(body.Provider)
	if providerName != "claude-code" && providerName != "gemini" {
		writeError(w, http.StatusBadRequest, "invalid_request", "provider must be claude-code or gemini")
		return
	}
	pkce, err := oauth.NewPKCE()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "oauth_error", "could not start the login: "+err.Error())
		return
	}
	redirectURI := s.callbackURL()
	var authURL string
	switch providerName {
	case "claude-code":
		authURL = oauth.ClaudeCodeAuthURL(redirectURI, pkce)
	case "gemini":
		tc, err := s.tokenClientFor("gemini")
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
			return
		}
		authURL = oauth.GoogleAuthURL(tc.ClientID, redirectURI, pkce)
	}
	s.oauthMu.Lock()
	if s.pending == nil {
		s.pending = make(map[string]pendingLogin)
	}
	s.pending[pkce.State] = pendingLogin{
		provider:    providerName,
		verifier:    pkce.Verifier,
		redirectURI: redirectURI,
		expiresAt:   time.Now().Add(10 * time.Minute),
	}
	s.oauthMu.Unlock()
	writeJSON(w, http.StatusOK, map[string]any{
		"auth_url": authURL, "state": pkce.State, "provider": providerName,
	})
}

// oauth returns the store and reload hook (nil-safe).
func (s *Server) oauth() (*oauth.Store, func() error) {
	s.oauthMu.Lock()
	defer s.oauthMu.Unlock()
	return s.oauthStore, s.oauthReload
}

// exchangeCallback completes a login: it checks the state against the
// pending login (CSRF protection), swaps the code for tokens, and
// stores the connection. The redirectURI must match the one the login
// started with.
func (s *Server) exchangeCallback(ctx context.Context, code, state string) (oauth.Connection, error) {
	store, reload := s.oauth()
	if store == nil {
		return oauth.Connection{}, fmt.Errorf("OAuth is not configured on this server")
	}
	s.oauthMu.Lock()
	pending, ok := s.pending[state]
	if ok {
		delete(s.pending, state)
	}
	s.oauthMu.Unlock()
	if !ok {
		return oauth.Connection{}, fmt.Errorf("this login session is unknown or already used — start again from Connect")
	}
	if time.Now().After(pending.expiresAt) {
		return oauth.Connection{}, fmt.Errorf("this login expired (10 minutes) — start again from Connect")
	}
	tc, err := s.tokenClientFor(pending.provider)
	if err != nil {
		return oauth.Connection{}, err
	}
	resp, err := tc.ExchangeCode(ctx, code, pending.verifier, pending.redirectURI)
	if err != nil {
		return oauth.Connection{}, fmt.Errorf("token exchange failed: %w", err)
	}
	account := "Claude.ai account"
	if pending.provider == "gemini" {
		userinfoURL := oauth.GoogleUserinfoURL
		if s.userinfoURL != "" {
			userinfoURL = s.userinfoURL
		}
		if acct, err := oauth.FetchGoogleAccount(ctx, nil, userinfoURL, resp.AccessToken); err == nil && acct.Email != "" {
			account = acct.Email
		} else {
			account = "Google account"
		}
	}
	expiresIn := resp.ExpiresIn
	if expiresIn <= 0 {
		expiresIn = 3600
	}
	conn := oauth.Connection{
		Provider:     pending.provider,
		Account:      account,
		AccessToken:  resp.AccessToken,
		RefreshToken: resp.RefreshToken,
		ExpiresAt:    time.Now().Add(time.Duration(expiresIn) * time.Second),
	}
	if resp.Scope != "" {
		conn.Scopes = strings.Fields(resp.Scope)
	}
	if err := store.Add(conn); err != nil {
		return oauth.Connection{}, fmt.Errorf("save connection: %w", err)
	}
	if reload != nil {
		if err := reload(); err != nil {
			// The connection is stored; the router picks it up on the
			// next reload. Log it rather than failing the login.
			log.Printf("oauth: reload after %s connect failed: %v", pending.provider, err)
		}
	}
	return conn, nil
}

// handleCallback is the browser redirect target after a provider login.
// It shows a plain success/error page — the dashboard polls /api/oauth
// and updates itself.
func (s *Server) handleCallback(w http.ResponseWriter, r *http.Request) {
	if errParam := r.URL.Query().Get("error"); errParam != "" {
		s.writeCallbackPage(w, false, "The login was not completed", "The provider said: "+errParam+". Close this tab and try again from Connect.")
		return
	}
	code := r.URL.Query().Get("code")
	state := r.URL.Query().Get("state")
	if code == "" || state == "" {
		s.writeCallbackPage(w, false, "Nothing to connect", "This page needs a code and state from the provider. Close this tab and start again from Connect.")
		return
	}
	conn, err := s.exchangeCallback(r.Context(), code, state)
	if err != nil {
		s.writeCallbackPage(w, false, "Could not finish the login", err.Error())
		return
	}
	s.writeCallbackPage(w, true, "Connected to "+conn.Provider, "Signed in as "+conn.Account+". You can close this tab — Meguri will now show the connection on the dashboard.")
}

func (s *Server) writeCallbackPage(w http.ResponseWriter, ok bool, title, body string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	status := "✓"
	if !ok {
		status = "✕"
		w.WriteHeader(http.StatusBadRequest)
	}
	fmt.Fprintf(w, `<!DOCTYPE html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1">
<title>Meguri — %s</title>
<style>body{font-family:system-ui,sans-serif;background:#0f1115;color:#e8e8e8;display:flex;min-height:100vh;align-items:center;justify-content:center;margin:0;padding:24px}
main{max-width:480px;text-align:center}.mark{font-size:48px;color:%s}
h1{font-size:22px;margin:12px 0 8px}p{color:#9aa0a6;line-height:1.5}</style></head>
<body><main><div class="mark">%s</div><h1>%s</h1><p>%s</p></main></body></html>`,
		title, map[bool]string{true: "#7bc96f", false: "#e06c75"}[ok], status, title, body)
}

type oauthExchangeRequest struct {
	CallbackURL string `json:"callback_url"`
}

// handleOAuthExchange completes a login from a callback URL the user
// pasted by hand (the fallback when the browser does not return to
// localhost by itself).
func (s *Server) handleOAuthExchange(w http.ResponseWriter, r *http.Request) {
	var body oauthExchangeRequest
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "invalid JSON body")
		return
	}
	code, state, err := oauth.ParseCallbackURL(body.CallbackURL)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	conn, err := s.exchangeCallback(r.Context(), code, state)
	if err != nil {
		writeError(w, http.StatusBadRequest, "oauth_error", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "connection": conn.Public()})
}

type oauthDisconnectRequest struct {
	Provider string `json:"provider"`
	Account  string `json:"account"`
}

// handleOAuthDisconnect signs an account out: its tokens are deleted
// from the store and the provider is rebuilt without it.
func (s *Server) handleOAuthDisconnect(w http.ResponseWriter, r *http.Request) {
	store, reload := s.oauth()
	if store == nil {
		writeError(w, http.StatusServiceUnavailable, "oauth_unavailable", "OAuth is not configured on this server")
		return
	}
	var body oauthDisconnectRequest
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "invalid JSON body")
		return
	}
	providerName := strings.TrimSpace(body.Provider)
	account := strings.TrimSpace(body.Account)
	if providerName == "" || account == "" {
		writeError(w, http.StatusBadRequest, "invalid_request", "provider and account are required")
		return
	}
	removed, err := store.Remove(providerName, account)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "oauth_error", err.Error())
		return
	}
	if !removed {
		writeError(w, http.StatusNotFound, "not_found", "no such connection")
		return
	}
	if reload != nil {
		if err := reload(); err != nil {
			log.Printf("oauth: reload after %s disconnect failed: %v", providerName, err)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// handleOAuthList lists the connections (tokens stripped), round-robin
// flags and disabled models per OAuth provider, for the dashboard.
func (s *Server) handleOAuthList(w http.ResponseWriter, r *http.Request) {
	store, _ := s.oauth()
	if store == nil {
		writeError(w, http.StatusServiceUnavailable, "oauth_unavailable", "OAuth is not configured on this server")
		return
	}
	out := make([]map[string]any, 0, len(oauthProviders))
	for _, name := range oauthProviders {
		out = append(out, map[string]any{
			"provider":        name,
			"connections":     store.PublicConnections(name),
			"round_robin":     store.RoundRobin(name),
			"disabled_models": store.Disabled(name),
		})
	}
	writeJSON(w, http.StatusOK, out)
}

type oauthRoundRobinRequest struct {
	Provider string `json:"provider"`
	Enabled  bool   `json:"enabled"`
}

// handleOAuthRoundRobin turns per-connection rotation on or off.
func (s *Server) handleOAuthRoundRobin(w http.ResponseWriter, r *http.Request) {
	store, _ := s.oauth()
	if store == nil {
		writeError(w, http.StatusServiceUnavailable, "oauth_unavailable", "OAuth is not configured on this server")
		return
	}
	var body oauthRoundRobinRequest
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "invalid JSON body")
		return
	}
	if strings.TrimSpace(body.Provider) == "" {
		writeError(w, http.StatusBadRequest, "invalid_request", "provider is required")
		return
	}
	if err := store.SetRoundRobin(body.Provider, body.Enabled); err != nil {
		writeError(w, http.StatusInternalServerError, "oauth_error", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

type oauthModelsRequest struct {
	Provider string   `json:"provider"`
	Disabled []string `json:"disabled"`
}

// handleOAuthModels replaces the provider's disabled-model list. The
// router is rebuilt so the change takes effect immediately.
func (s *Server) handleOAuthModels(w http.ResponseWriter, r *http.Request) {
	store, reload := s.oauth()
	if store == nil {
		writeError(w, http.StatusServiceUnavailable, "oauth_unavailable", "OAuth is not configured on this server")
		return
	}
	var body oauthModelsRequest
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "invalid JSON body")
		return
	}
	if strings.TrimSpace(body.Provider) == "" {
		writeError(w, http.StatusBadRequest, "invalid_request", "provider is required")
		return
	}
	disabled := body.Disabled
	if disabled == nil {
		disabled = []string{}
	}
	if err := store.SetDisabled(body.Provider, disabled); err != nil {
		writeError(w, http.StatusInternalServerError, "oauth_error", err.Error())
		return
	}
	if reload != nil {
		if err := reload(); err != nil {
			writeError(w, http.StatusBadRequest, "invalid_request", "could not apply the change: "+err.Error())
			return
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// --- provider status for the dashboard ---

// isPlaceholderKey reports whether a key is a placeholder from the
// example config (or an obvious "fill me in" value) rather than a real
// key. Such keys always fail discovery with 401, so the dashboard says
// so instead of showing an empty model list.
func isPlaceholderKey(key string) bool {
	return strings.HasPrefix(key, "REPLACE-WITH-YOUR-") ||
		strings.HasPrefix(key, "gsk-REPLACE-") ||
		strings.HasPrefix(key, "sk-REPLACE-") ||
		strings.HasPrefix(key, "AIza-REPLACE-")
}

// providerStatus computes one provider's dashboard status:
//
//	ready          built and serving models
//	key-rejected   built, but discovery failed with 401 (bad/rejected key)
//	discovery-failed built, but discovery failed for another reason
//	no-models      built, but no models and no discovery error
//	no-key         not built: an API-key provider with no keys
//	no-connection  not built: an OAuth provider with no connection
//	dormant        not built for another reason
func (s *Server) providerStatus(pc config.ProviderConfig) (string, string) {
	rt := s.rt.Load()
	p, built := rt.Provider(pc.Name)
	if !built {
		if pc.Kind == config.KindOAuth {
			store, _ := s.oauth()
			if store != nil && store.HasConnection(pc.Name) {
				return "dormant", ""
			}
			return "no-connection", ""
		}
		if len(pc.Keys) == 0 {
			return "no-key", ""
		}
		return "dormant", ""
	}
	if len(p.Models()) > 0 {
		return "ready", ""
	}
	if err := rt.DiscoveryErrors()[pc.Name]; err != nil {
		if provider.StatusCodeOf(err) == 401 {
			return "key-rejected", err.Error()
		}
		return "discovery-failed", err.Error()
	}
	return "no-models", ""
}

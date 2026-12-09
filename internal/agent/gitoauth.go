package agent

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Git OAuth (C15): authorization URL + code exchange for GitHub
// and GitLab, in addition to the PAT flow that already existed.
// The user creates an OAuth App on the host (BYO client id /
// secret — Meguri ships no client secret), starts the flow from
// Settings > Integrasi with that client id, authorizes in the
// browser, and Meguri exchanges the code for a token and stores
// it encrypted exactly like a PAT (auth_kind "oauth_token").
// Nothing about the flow is faked: an unknown host, a wrong or
// expired state, or a token endpoint error all fail honestly.
//
// Endpoints are overridable per host (Service.GitOAuthOverride)
// so tests can point them at a local fake server.

// GitOAuthEndpoints holds one host's OAuth URLs.
type GitOAuthEndpoints struct {
	AuthURL  string
	TokenURL string
	APIBase  string
	Scope    string
}

// gitOAuthDefaults is the real endpoint table.
func gitOAuthDefaults(hostID string) (GitOAuthEndpoints, bool) {
	switch hostID {
	case "github":
		return GitOAuthEndpoints{
			AuthURL:  "https://github.com/login/oauth/authorize",
			TokenURL: "https://github.com/login/oauth/access_token",
			APIBase:  "https://api.github.com",
			Scope:    "repo",
		}, true
	case "gitlab":
		return GitOAuthEndpoints{
			AuthURL:  "https://gitlab.com/oauth/authorize",
			TokenURL: "https://gitlab.com/oauth/token",
			APIBase:  "https://gitlab.com/api/v4",
			Scope:    "api read_user",
		}, true
	default:
		return GitOAuthEndpoints{}, false
	}
}

func (s *Service) gitOAuthEndpoints(hostID string) (GitOAuthEndpoints, bool) {
	if s.GitOAuthOverride != nil {
		if ep, ok := s.GitOAuthOverride[hostID]; ok {
			return ep, true
		}
	}
	return gitOAuthDefaults(hostID)
}

// gitOAuthState is one pending authorization flow.
type gitOAuthState struct {
	Host        string
	ClientID    string
	RedirectURI string
	ExpiresAt   time.Time
}

// gitOAuthTTL bounds a pending flow: the user has 10 minutes to
// finish the browser authorization.
const gitOAuthTTL = 10 * time.Minute

func newOAuthState() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// StartGitOAuth builds the authorization URL the user opens in
// the browser and records the state that guards the callback
// against CSRF. clientID is the host OAuth App's client id (BYO);
// redirectURI is Meguri's localhost callback (or the paste-back
// URI the UI shows when the browser cannot redirect back).
func (s *Service) StartGitOAuth(host, clientID, redirectURI string) (authURL, state string, err error) {
	ep, ok := s.gitOAuthEndpoints(host)
	if !ok {
		return "", "", fmt.Errorf("agent: OAuth is not supported for git host %q (use a personal access token)", host)
	}
	if strings.TrimSpace(clientID) == "" {
		return "", "", fmt.Errorf("agent: OAuth client id is required — create an OAuth App on %s first", gitHostName(host))
	}
	if strings.TrimSpace(redirectURI) == "" {
		redirectURI = "http://localhost:8080/oauth/callback"
	}
	state = newOAuthState()
	s.oauthMu.Lock()
	s.oauthStates[state] = gitOAuthState{Host: host, ClientID: strings.TrimSpace(clientID), RedirectURI: redirectURI, ExpiresAt: time.Now().Add(gitOAuthTTL)}
	s.oauthMu.Unlock()
	q := url.Values{}
	q.Set("client_id", strings.TrimSpace(clientID))
	q.Set("redirect_uri", redirectURI)
	q.Set("response_type", "code")
	q.Set("scope", ep.Scope)
	q.Set("state", state)
	return ep.AuthURL + "?" + q.Encode(), state, nil
}

// CompleteGitOAuth exchanges the authorization code for a token,
// verifies it against the host's "who am I" endpoint, and stores
// the connection encrypted (auth_kind "oauth_token"). The state
// is single-use: it is consumed whether the exchange succeeds or
// not, and an unknown/expired state is refused.
func (s *Service) CompleteGitOAuth(ctx context.Context, host, code, state, clientSecret, redirectURI string) (*Integration, error) {
	ep, ok := s.gitOAuthEndpoints(host)
	if !ok {
		return nil, fmt.Errorf("agent: OAuth is not supported for git host %q", host)
	}
	s.oauthMu.Lock()
	st, found := s.oauthStates[state]
	if found {
		delete(s.oauthStates, state)
	}
	s.oauthMu.Unlock()
	if !found {
		return nil, fmt.Errorf("agent: unknown or already-used OAuth state — start the Git OAuth flow again")
	}
	if time.Now().After(st.ExpiresAt) {
		return nil, fmt.Errorf("agent: OAuth flow expired — start the Git OAuth flow again")
	}
	if st.Host != host {
		return nil, fmt.Errorf("agent: OAuth state belongs to another git host")
	}
	if strings.TrimSpace(code) == "" {
		return nil, fmt.Errorf("agent: authorization code is required")
	}
	if strings.TrimSpace(clientSecret) == "" {
		return nil, fmt.Errorf("agent: OAuth client secret is required to exchange the code")
	}
	if strings.TrimSpace(redirectURI) == "" {
		redirectURI = st.RedirectURI
	}
	token, err := s.exchangeGitOAuthCode(ctx, ep, host, st.ClientID, clientSecret, code, redirectURI)
	if err != nil {
		return nil, err
	}
	login, err := testGitToken(ctx, GitHosts[host], apiBaseForOAuth(ep, s.GitAPIBase[host]), token)
	if err != nil {
		return nil, fmt.Errorf("agent: OAuth token from %s did not verify: %w", gitHostName(host), err)
	}
	return s.Connect(ctx, host, login, "oauth_token", token, "")
}

// apiBaseForOAuth prefers the OAuth endpoint's API base (tests
// override it), falling back to the Git API override, then the
// host default ("" lets testGitToken use the host default).
func apiBaseForOAuth(ep GitOAuthEndpoints, gitAPIBase string) string {
	if ep.APIBase != "" {
		return ep.APIBase
	}
	return gitAPIBase
}

// exchangeGitOAuthCode POSTs the code to the host token endpoint
// (form-encoded, like the host expects) and returns the access
// token. GitHub answers JSON when asked; GitLab answers JSON by
// default.
func (s *Service) exchangeGitOAuthCode(ctx context.Context, ep GitOAuthEndpoints, host, clientID, clientSecret, code, redirectURI string) (string, error) {
	form := url.Values{}
	form.Set("client_id", clientID)
	form.Set("client_secret", clientSecret)
	form.Set("code", code)
	form.Set("redirect_uri", redirectURI)
	if host == "gitlab" {
		form.Set("grant_type", "authorization_code")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, ep.TokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return "", fmt.Errorf("agent: OAuth token request: %w", err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "meguri-agent-mode")
	resp, err := gitHTTP.Do(req)
	if err != nil {
		return "", fmt.Errorf("agent: OAuth token exchange on %s: %w", gitHostName(host), err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("agent: OAuth token exchange on %s failed (%d): %s", gitHostName(host), resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	var parsed struct {
		AccessToken string `json:"access_token"`
		TokenType   string `json:"token_type"`
		Error       string `json:"error"`
		ErrorDesc   string `json:"error_description"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return "", fmt.Errorf("agent: OAuth token exchange on %s: bad response", gitHostName(host))
	}
	if parsed.Error != "" {
		return "", fmt.Errorf("agent: OAuth token exchange on %s failed: %s", gitHostName(host), parsed.ErrorDesc)
	}
	if parsed.AccessToken == "" {
		return "", fmt.Errorf("agent: OAuth token exchange on %s returned no access token", gitHostName(host))
	}
	return parsed.AccessToken, nil
}

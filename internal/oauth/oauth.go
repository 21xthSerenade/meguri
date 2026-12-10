// Package oauth implements the "Connections" login flows: Auth Code +
// PKCE against claude.ai (Claude Code) and accounts.google.com (Gemini),
// plus the local token store (data/meguri-oauth.json).
//
// The flows are public-client OAuth: there is no client secret to keep.
// Claude Code reuses Anthropic's own public client id (the same one the
// Claude Code CLI uses) because Anthropic offers no way to register one;
// Google uses a client id Meguri registers itself (see README).
package oauth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Claude Code's public OAuth client: the same client id the Claude Code
// CLI uses. It is public (no secret) — PKCE protects the code exchange.
// Anthropic offers no registration for a Meguri-owned client, so this
// is the only way the flow works (see the Risk Notice in the README).
const (
	ClaudeCodeClientID     = "9d1c250a-e61b-44d9-88ed-5944d1962f5e"
	ClaudeCodeAuthorizeURL = "https://claude.ai/oauth/authorize"
	ClaudeCodeTokenURL     = "https://console.anthropic.com/v1/oauth/token"
	ClaudeCodeScope        = "org:create_api_key user:profile user:inference"
)

// Google OAuth endpoints. The client id is Meguri's own, registered in
// Google Cloud Console and set in the config (oauth_client_id); the
// flow is a public desktop-app client, so there is no client secret.
const (
	GoogleAuthorizeURL = "https://accounts.google.com/o/oauth2/v2/auth"
	GoogleTokenURL     = "https://oauth2.googleapis.com/token"
	GoogleScope        = "https://www.googleapis.com/auth/generative-language openid email"
	GoogleUserinfoURL  = "https://openidconnect.googleapis.com/v1/userinfo"
)

// PKCE is one login attempt's proof: the verifier is kept server-side,
// the challenge goes in the authorize URL, and the state guards the
// callback against CSRF.
type PKCE struct {
	Verifier  string
	Challenge string
	State     string
}

// NewPKCE generates a fresh PKCE + state: a 43-character verifier (32
// random bytes, base64url) and a random state.
func NewPKCE() (PKCE, error) {
	verifier, err := randomBase64URL(32)
	if err != nil {
		return PKCE{}, err
	}
	state, err := randomBase64URL(24)
	if err != nil {
		return PKCE{}, err
	}
	return PKCE{Verifier: verifier, Challenge: Challenge(verifier), State: state}, nil
}

// Challenge derives the S256 code challenge for a verifier.
func Challenge(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

func randomBase64URL(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// ClaudeCodeAuthURL builds the authorize URL for a Claude Code login.
func ClaudeCodeAuthURL(redirectURI string, pkce PKCE) string {
	q := url.Values{
		"code":                  {"true"},
		"client_id":             {ClaudeCodeClientID},
		"response_type":         {"code"},
		"redirect_uri":          {redirectURI},
		"scope":                 {ClaudeCodeScope},
		"code_challenge":        {pkce.Challenge},
		"code_challenge_method": {"S256"},
		"state":                 {pkce.State},
	}
	return ClaudeCodeAuthorizeURL + "?" + q.Encode()
}

// GoogleAuthURL builds the authorize URL for a Gemini (Google) login.
func GoogleAuthURL(clientID, redirectURI string, pkce PKCE) string {
	q := url.Values{
		"client_id":             {clientID},
		"redirect_uri":          {redirectURI},
		"response_type":         {"code"},
		"scope":                 {GoogleScope},
		"access_type":           {"offline"},
		"prompt":                {"consent"},
		"code_challenge":        {pkce.Challenge},
		"code_challenge_method": {"S256"},
		"state":                 {pkce.State},
	}
	return GoogleAuthorizeURL + "?" + q.Encode()
}

// ParseCallbackURL extracts the code and state from a callback URL the
// user pasted manually (the fallback when the browser does not return
// to localhost by itself).
func ParseCallbackURL(raw string) (code, state string, err error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return "", "", fmt.Errorf("invalid callback URL: %w", err)
	}
	q := u.Query()
	code, state = q.Get("code"), q.Get("state")
	if code == "" || state == "" {
		return "", "", fmt.Errorf("callback URL has no code and state — paste the full URL from the browser address bar")
	}
	return code, state, nil
}

// ParseCallbackCode extracts just the code from a callback URL
// whose provider returns no state (OpenRouter: ?code= only).
func ParseCallbackCode(raw string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return "", fmt.Errorf("invalid callback URL: %w", err)
	}
	if code := u.Query().Get("code"); code != "" {
		return code, nil
	}
	return "", fmt.Errorf("callback URL has no code — paste the full URL from the browser address bar")
}

// TokenResponse is the token endpoint's answer. RefreshToken is empty
// when the provider did not rotate it (keep the old one then).
type TokenResponse struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	ExpiresIn    int    `json:"expires_in"`
	Scope        string `json:"scope"`
	TokenType    string `json:"token_type"`
}

// TokenClient talks to one provider's token endpoint (form-encoded).
// HTTP is the transport override (tests); UserAgent overrides the
// User-Agent header (Qwen's WAF blocks Go's default
// "Go-http-client/1.1", so Qwen requests send the CLI's "node").
// MintKeyURL, when set, turns Refresh into a Muse key mint: the
// "refresh token" is the Meta identity token, and Refresh mints a
// fresh LLM|... chat key from it instead of posting a
// refresh_token grant (Meta's identity token cannot be refreshed).
type TokenClient struct {
	TokenURL     string
	ClientID     string
	ClientSecret string // "" for public clients (PKCE only)
	MintKeyURL   string // Muse only: mint endpoint for refresh-mint
	HTTP         *http.Client
	UserAgent    string
}

// ExchangeCode swaps an authorization code + PKCE verifier for tokens.
func (c *TokenClient) ExchangeCode(ctx context.Context, code, verifier, redirectURI string) (TokenResponse, error) {
	return c.postForm(ctx, url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {code},
		"redirect_uri":  {redirectURI},
		"client_id":     {c.ClientID},
		"code_verifier": {verifier},
	})
}

// Refresh swaps a refresh token for a new access token (and usually a
// rotated refresh token). With MintKeyURL set (Muse), the refresh
// token is the Meta identity token and Refresh mints a fresh chat
// key from it; the returned TokenResponse carries the minted key as
// the access token with MuseMintedKeyLifetime as the expiry.
func (c *TokenClient) Refresh(ctx context.Context, refreshToken string) (TokenResponse, error) {
	if c.MintKeyURL != "" {
		key, err := MintMuseKey(ctx, c.HTTP, c.MintKeyURL, refreshToken)
		if err != nil {
			return TokenResponse{}, err
		}
		return TokenResponse{AccessToken: key, ExpiresIn: int(MuseMintedKeyLifetime / time.Second)}, nil
	}
	return c.postForm(ctx, url.Values{
		"grant_type":    {"refresh_token"},
		"refresh_token": {refreshToken},
		"client_id":     {c.ClientID},
	})
}

func (c *TokenClient) postForm(ctx context.Context, form url.Values) (TokenResponse, error) {
	if c.ClientSecret != "" {
		form.Set("client_secret", c.ClientSecret)
	}
	client := c.HTTP
	if client == nil {
		client = &http.Client{Timeout: 30 * time.Second}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.TokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return TokenResponse{}, fmt.Errorf("build token request: %w", err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	// GitHub's token endpoint answers form-encoded by default and
	// JSON only when asked; Claude/Google answer JSON either way.
	req.Header.Set("Accept", "application/json")
	if c.UserAgent != "" {
		req.Header.Set("User-Agent", c.UserAgent)
	}
	resp, err := client.Do(req)
	if err != nil {
		return TokenResponse{}, fmt.Errorf("token request: %w", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return TokenResponse{}, fmt.Errorf("token endpoint HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	var out TokenResponse
	if err := json.Unmarshal(raw, &out); err != nil {
		return TokenResponse{}, fmt.Errorf("decode token response: %w", err)
	}
	if out.AccessToken == "" {
		return TokenResponse{}, fmt.Errorf("token endpoint returned no access token")
	}
	return out, nil
}

// IsInvalidGrant reports whether a token-endpoint error means the
// grant itself is dead (revoked/expired refresh token or code): the
// provider's answer contains invalid_grant. Callers treat that as
// "log in again" instead of a transient failure worth retrying.
func IsInvalidGrant(err error) bool {
	if err == nil {
		return false
	}
	return strings.Contains(err.Error(), "invalid_grant")
}

// GoogleAccount is the display identity for a Google connection,
// fetched best-effort from the OpenID userinfo endpoint.
type GoogleAccount struct {
	Email string `json:"email"`
	Name  string `json:"name"`
}

// FetchGoogleAccount asks the userinfo endpoint who this token belongs
// to. It is best-effort: callers fall back to a generic account name
// when it fails.
func FetchGoogleAccount(ctx context.Context, httpClient *http.Client, userinfoURL, accessToken string) (GoogleAccount, error) {
	client := httpClient
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, userinfoURL, nil)
	if err != nil {
		return GoogleAccount{}, err
	}
	req.Header.Set("Authorization", "Bearer "+accessToken)
	resp, err := client.Do(req)
	if err != nil {
		return GoogleAccount{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return GoogleAccount{}, fmt.Errorf("userinfo HTTP %d", resp.StatusCode)
	}
	var out GoogleAccount
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return GoogleAccount{}, err
	}
	return out, nil
}

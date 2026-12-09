// Device-flow endpoints (RFC 8628) and public clients, verified
// 2026-12-09 against the providers' own CLIs/plugins (not guessed):
package oauth

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

//   - Qwen: the qwen-code CLI's device flow — device code
//     https://chat.qwen.ai/api/v1/oauth2/device/code, token
//     https://chat.qwen.ai/api/v1/oauth2/token, public client id
//     f0304373b74a44d2b584a3fb70ca9e56, scopes "openid profile email
//     model.completion", PKCE (S256). Unofficial: Qwen does not
//     document these endpoints; the flow reuses the CLI's client.
//     Qwen's free OAuth tier was discontinued 2026-04-15, so the
//     login still works but free quota is gone.
//     Live-probed 2026-12-09: the device-code endpoint answers a
//     real device code (verification_uri
//     https://chat.qwen.ai/authorize, expires_in 900, no interval
//     field) — but only with a non-Go User-Agent: Alibaba's WAF
//     blocks Go's default "Go-http-client/1.1" with a 405 block
//     page, so Qwen OAuth requests send the CLI's "node" UA.
//   - GitHub: the documented device flow — device code
//     https://github.com/login/device/code, token
//     https://github.com/login/oauth/access_token. The client id is
//     the user's own GitHub OAuth App id (BYO, from meguri.yaml).
//   - AWS Builder ID (Amazon Q / Kiro): the AWS SSO OIDC API —
//     client registration + device authorization + token under
//     https://oidc.{region}.amazonaws.com, start URL
//     https://view.awsapps.com/start. No pre-registered client id:
//     the client is registered on the fly (public client).
//     NOTE: the OIDC API host is oidc.{region}.amazonaws.com —
//     portal.sso.{region}.amazonaws.com is the user-facing portal
//     and 404s /client/register (probed live 2026-12-09).
const (
	QwenDeviceCodeURL = "https://chat.qwen.ai/api/v1/oauth2/device/code"
	QwenTokenURL      = "https://chat.qwen.ai/api/v1/oauth2/token"
	QwenClientID      = "f0304373b74a44d2b584a3fb70ca9e56"
	QwenScope         = "openid profile email model.completion"

	GitHubDeviceCodeURL = "https://github.com/login/device/code"
	GitHubTokenURL      = "https://github.com/login/oauth/access_token"
	GitHubUserURL       = "https://api.github.com/user"
	GitHubScope         = "read:user"

	// SSORegion is the AWS region whose SSO OIDC API serves
	// Builder ID device logins. SSOOIDCBase builds the OIDC API
	// base URL.
	SSORegion     = "us-east-1"
	SSOStartURL   = "https://view.awsapps.com/start"
	SSOClientName = "meguri"
)

// SSOOIDCBase returns the SSO OIDC API base for a region
// (https://oidc.{region}.amazonaws.com).
func SSOOIDCBase(region string) string {
	if strings.TrimSpace(region) == "" {
		region = SSORegion
	}
	return "https://oidc." + strings.TrimSpace(region) + ".amazonaws.com"
}

// DeviceCodeResponse is a device authorization endpoint's answer
// (RFC 8628).
type DeviceCodeResponse struct {
	DeviceCode              string `json:"device_code"`
	UserCode                string `json:"user_code"`
	VerificationURI         string `json:"verification_uri"`
	VerificationURIComplete string `json:"verification_uri_complete"`
	ExpiresIn               int    `json:"expires_in"`
	Interval                int    `json:"interval"`
}

// RequestDeviceCode asks a device-code endpoint for a user code.
// form carries the endpoint's parameters (client_id, scope,
// code_challenge, ...); the caller builds it per provider.
// userAgent overrides the User-Agent header when non-empty (Qwen's
// WAF blocks Go's default UA — the CLI sends "node"). The response
// is decoded with a streaming decoder so trailing bytes after the
// JSON body (seen from some egress proxies) do not break it.
func RequestDeviceCode(ctx context.Context, httpClient *http.Client, endpoint string, form url.Values, userAgent string) (DeviceCodeResponse, error) {
	client := httpClient
	if client == nil {
		client = &http.Client{Timeout: 30 * time.Second}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return DeviceCodeResponse{}, fmt.Errorf("build device code request: %w", err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	if userAgent != "" {
		req.Header.Set("User-Agent", userAgent)
	}
	resp, err := client.Do(req)
	if err != nil {
		return DeviceCodeResponse{}, fmt.Errorf("device code request: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
		return DeviceCodeResponse{}, fmt.Errorf("device code endpoint HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	var out DeviceCodeResponse
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64*1024)).Decode(&out); err != nil {
		return DeviceCodeResponse{}, fmt.Errorf("decode device code response: %w", err)
	}
	if out.DeviceCode == "" || out.UserCode == "" {
		return DeviceCodeResponse{}, fmt.Errorf("device code endpoint returned no device/user code")
	}
	return out, nil
}

// ExchangeDeviceCode swaps a device code for tokens (RFC 8628 grant).
// verifier is the PKCE verifier when the flow uses PKCE (Qwen);
// clientSecret is sent when the flow registered a secret (AWS SSO
// OIDC). Either may be "".
func (c *TokenClient) ExchangeDeviceCode(ctx context.Context, deviceCode, verifier, clientSecret string) (TokenResponse, error) {
	form := url.Values{
		"grant_type":  {"urn:ietf:params:oauth:grant-type:device_code"},
		"device_code": {deviceCode},
		"client_id":   {c.ClientID},
	}
	if verifier != "" {
		form.Set("code_verifier", verifier)
	}
	if clientSecret != "" {
		form.Set("client_secret", clientSecret)
	}
	return c.postForm(ctx, form)
}

// IsAuthorizationPending reports whether a device-token error means
// the user has not authorized yet (poll again): the provider's
// answer contains authorization_pending / AuthorizationPending.
func IsAuthorizationPending(err error) bool {
	if err == nil {
		return false
	}
	s := err.Error()
	return strings.Contains(s, "authorization_pending") || strings.Contains(s, "AuthorizationPending")
}

// IsSlowDown reports whether the provider asks the poller to slow
// down: slow_down / SlowDownException in the answer.
func IsSlowDown(err error) bool {
	if err == nil {
		return false
	}
	s := err.Error()
	return strings.Contains(s, "slow_down") || strings.Contains(s, "SlowDown")
}

// IsDeviceExpired reports whether the device code itself expired or
// was denied: expired_token / ExpiredToken / access_denied in the
// answer.
func IsDeviceExpired(err error) bool {
	if err == nil {
		return false
	}
	s := err.Error()
	return strings.Contains(s, "expired_token") || strings.Contains(s, "ExpiredToken") ||
		strings.Contains(s, "access_denied") || strings.Contains(s, "AccessDenied")
}

// RegisterSSOClient registers a public client with AWS SSO OIDC
// (POST {portal}/client/register). It returns the client id + secret
// the device flow needs. The credentials are returned to the caller,
// never stored by this package.
func RegisterSSOClient(ctx context.Context, httpClient *http.Client, portalBase, clientName string) (clientID, clientSecret string, err error) {
	client := httpClient
	if client == nil {
		client = &http.Client{Timeout: 30 * time.Second}
	}
	raw, _ := json.Marshal(map[string]string{"clientName": clientName, "clientType": "public"})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimSuffix(portalBase, "/")+"/client/register", strings.NewReader(string(raw)))
	if err != nil {
		return "", "", fmt.Errorf("build SSO client registration: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return "", "", fmt.Errorf("SSO client registration: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
		return "", "", fmt.Errorf("SSO client registration HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var out struct {
		ClientID     string `json:"clientId"`
		ClientSecret string `json:"clientSecret"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64*1024)).Decode(&out); err != nil {
		return "", "", fmt.Errorf("decode SSO client registration: %w", err)
	}
	if out.ClientID == "" || out.ClientSecret == "" {
		return "", "", fmt.Errorf("SSO client registration returned no client id/secret")
	}
	return out.ClientID, out.ClientSecret, nil
}

// --- AWS SSO OIDC dialect ---
//
// The SSO OIDC API is rest-json, not OAuth form-encoded: requests
// are JSON bodies with camelCase keys (clientId, startUrl,
// grantType, deviceCode) and answers are camelCase JSON. Sending
// the standard form-encoded snake_case body gets HTTP 400
// invalid_request (probed live 2026-12-09). Errors are JSON with
// a __type like AuthorizationPendingException / SlowDownException /
// ExpiredTokenException, which the Is* helpers below match by
// substring.

// ssoDeviceCodeResponse is a StartDeviceAuthorization answer.
type ssoDeviceCodeResponse struct {
	DeviceCode              string `json:"deviceCode"`
	UserCode                string `json:"userCode"`
	VerificationURI         string `json:"verificationUri"`
	VerificationURIComplete string `json:"verificationUriComplete"`
	ExpiresIn               int    `json:"expiresIn"`
	Interval                int    `json:"interval"`
}

// RequestSSODeviceCode starts an AWS SSO OIDC device authorization:
// POST {oidcBase}/device_authorization with a JSON body.
func RequestSSODeviceCode(ctx context.Context, httpClient *http.Client, oidcBase, clientID, clientSecret, startURL string) (DeviceCodeResponse, error) {
	client := httpClient
	if client == nil {
		client = &http.Client{Timeout: 30 * time.Second}
	}
	raw, _ := json.Marshal(map[string]string{
		"clientId": clientID, "clientSecret": clientSecret, "startUrl": startURL,
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimSuffix(oidcBase, "/")+"/device_authorization", strings.NewReader(string(raw)))
	if err != nil {
		return DeviceCodeResponse{}, fmt.Errorf("build SSO device request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return DeviceCodeResponse{}, fmt.Errorf("SSO device request: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
		return DeviceCodeResponse{}, fmt.Errorf("SSO device endpoint HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var out ssoDeviceCodeResponse
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64*1024)).Decode(&out); err != nil {
		return DeviceCodeResponse{}, fmt.Errorf("decode SSO device response: %w", err)
	}
	if out.DeviceCode == "" || out.UserCode == "" {
		return DeviceCodeResponse{}, fmt.Errorf("SSO device endpoint returned no device/user code")
	}
	return DeviceCodeResponse{
		DeviceCode: out.DeviceCode, UserCode: out.UserCode,
		VerificationURI: out.VerificationURI, VerificationURIComplete: out.VerificationURIComplete,
		ExpiresIn: out.ExpiresIn, Interval: out.Interval,
	}, nil
}

// ssoTokenResponse is a CreateToken answer (camelCase).
type ssoTokenResponse struct {
	AccessToken  string `json:"accessToken"`
	RefreshToken string `json:"refreshToken"`
	TokenType    string `json:"tokenType"`
	ExpiresIn    int    `json:"expiresIn"`
}

// ExchangeSSODeviceCode swaps an SSO device code for tokens: POST
// {tokenURL} with a JSON body. Errors carry the raw body, so the
// IsAuthorizationPending / IsSlowDown / IsDeviceExpired helpers
// match the __type inside it.
func (c *TokenClient) ExchangeSSODeviceCode(ctx context.Context, deviceCode string) (TokenResponse, error) {
	raw, _ := json.Marshal(map[string]string{
		"clientId": c.ClientID, "clientSecret": c.ClientSecret,
		"grantType": "urn:ietf:params:oauth:grant-type:device_code", "deviceCode": deviceCode,
	})
	client := c.HTTP
	if client == nil {
		client = &http.Client{Timeout: 30 * time.Second}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.TokenURL, strings.NewReader(string(raw)))
	if err != nil {
		return TokenResponse{}, fmt.Errorf("build SSO token request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	if c.UserAgent != "" {
		req.Header.Set("User-Agent", c.UserAgent)
	}
	resp, err := client.Do(req)
	if err != nil {
		return TokenResponse{}, fmt.Errorf("SSO token request: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
		return TokenResponse{}, fmt.Errorf("SSO token endpoint HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var out ssoTokenResponse
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64*1024)).Decode(&out); err != nil {
		return TokenResponse{}, fmt.Errorf("decode SSO token response: %w", err)
	}
	if out.AccessToken == "" {
		return TokenResponse{}, fmt.Errorf("SSO token endpoint returned no access token")
	}
	return TokenResponse{
		AccessToken: out.AccessToken, RefreshToken: out.RefreshToken,
		TokenType: out.TokenType, ExpiresIn: out.ExpiresIn,
	}, nil
}

// fetched best-effort from the /user endpoint.
type GitHubAccount struct {
	Login string `json:"login"`
	Email string `json:"email"`
	Name  string `json:"name"`
}

// FetchGitHubAccount asks the GitHub /user endpoint who this token
// belongs to. It is best-effort: callers fall back to a generic
// account name when it fails.
func FetchGitHubAccount(ctx context.Context, httpClient *http.Client, userURL, accessToken string) (GitHubAccount, error) {
	client := httpClient
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, userURL, nil)
	if err != nil {
		return GitHubAccount{}, err
	}
	req.Header.Set("Authorization", "Bearer "+accessToken)
	req.Header.Set("Accept", "application/vnd.github+json")
	resp, err := client.Do(req)
	if err != nil {
		return GitHubAccount{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return GitHubAccount{}, fmt.Errorf("github user HTTP %d", resp.StatusCode)
	}
	var out GitHubAccount
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return GitHubAccount{}, err
	}
	return out, nil
}

package api

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"

	_ "github.com/21xthSerenade/meguri/internal/providers/catalog"
	_ "github.com/21xthSerenade/meguri/internal/providers/claudecode"
	_ "github.com/21xthSerenade/meguri/internal/providers/gemini"
)

// --- fake OAuth provider (authorize URL is never fetched; the token,
// device-code, SSO-register and userinfo endpoints are) ---

type fakeOAuth struct {
	t       *testing.T
	mu      sync.Mutex
	polls   map[string]int
	forms   map[string]url.Values // recorded device-code request forms, by path
	uas     map[string]string     // recorded User-Agent headers, by path
	srv     *httptest.Server
	baseURL string
}

func newFakeOAuth(t *testing.T) *fakeOAuth {
	t.Helper()
	f := &fakeOAuth{t: t, polls: map[string]int{}, forms: map[string]url.Values{}, uas: map[string]string{}}
	mux := http.NewServeMux()
	mux.HandleFunc("/token/", f.handleToken)
	mux.HandleFunc("/device/", f.handleDeviceCode)
	mux.HandleFunc("/sso/device_authorization", f.handleDeviceCode)
	mux.HandleFunc("/sso/client/register", f.handleSSORegister)
	mux.HandleFunc("/userinfo/google", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"email": "ayu@example.test", "name": "Ayu"})
	})
	mux.HandleFunc("/user/github", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"login": "octo", "email": "octo@example.test", "name": "Octo"})
	})
	f.srv = httptest.NewServer(mux)
	f.baseURL = f.srv.URL
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeOAuth) handleToken(w http.ResponseWriter, r *http.Request) {
	// The AWS SSO OIDC token endpoint speaks JSON with camelCase
	// keys; every other provider speaks form-encoded OAuth.
	if strings.HasSuffix(r.URL.Path, "/sso") {
		body, _ := io.ReadAll(r.Body)
		var req map[string]string
		_ = json.Unmarshal(body, &req)
		code := req["deviceCode"]
		f.mu.Lock()
		f.polls[code]++
		n := f.polls[code]
		f.mu.Unlock()
		if n < 3 {
			writeJSON(w, http.StatusBadRequest, map[string]any{"__type": "AuthorizationPendingException", "message": "Authorization pending"})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"accessToken": "at-device", "tokenType": "Bearer", "expiresIn": 3600,
		})
		return
	}
	_ = r.ParseForm()
	grant := r.Form.Get("grant_type")
	switch grant {
	case "authorization_code":
		if r.Form.Get("code") != "good-code" {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_grant"})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"access_token": "at-browser", "refresh_token": "rt-browser",
			"token_type": "Bearer", "expires_in": 3600,
		})
	case "urn:ietf:params:oauth:grant-type:device_code":
		code := r.Form.Get("device_code")
		f.mu.Lock()
		f.polls[code]++
		n := f.polls[code]
		f.mu.Unlock()
		if n < 3 {
			// The user has not authorized yet: poll again.
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "authorization_pending"})
			return
		}
		out := map[string]any{"access_token": "at-device", "token_type": "Bearer", "expires_in": 3600}
		if strings.HasPrefix(code, "dc-qwen") {
			out["refresh_token"] = "rt-device"
		}
		writeJSON(w, http.StatusOK, out)
	default:
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "unsupported_grant_type"})
	}
}

func (f *fakeOAuth) handleDeviceCode(w http.ResponseWriter, r *http.Request) {
	// The AWS SSO OIDC device endpoint speaks JSON with camelCase
	// keys; every other provider speaks form-encoded OAuth.
	if strings.HasSuffix(r.URL.Path, "/device_authorization") {
		body, _ := io.ReadAll(r.Body)
		var req map[string]string
		_ = json.Unmarshal(body, &req)
		f.mu.Lock()
		f.forms[r.URL.Path] = url.Values{
			"clientId":     {req["clientId"]},
			"clientSecret": {req["clientSecret"]},
			"startUrl":     {req["startUrl"]},
		}
		f.mu.Unlock()
		writeJSON(w, http.StatusOK, map[string]any{
			"deviceCode": "dc-sso", "userCode": "ABCD-EFGH",
			"verificationUri":         "https://example.test/activate",
			"verificationUriComplete": "https://example.test/activate?user_code=ABCD-EFGH",
			"expiresIn":               600, "interval": 1,
		})
		return
	}
	_ = r.ParseForm()
	f.mu.Lock()
	f.forms[r.URL.Path] = r.Form
	f.uas[r.URL.Path] = r.Header.Get("User-Agent")
	f.mu.Unlock()
	code := "dc-github"
	if strings.HasSuffix(r.URL.Path, "/qwen") {
		code = "dc-qwen"
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"device_code": code, "user_code": "ABCD-EFGH",
		"verification_uri":          "https://example.test/activate",
		"verification_uri_complete": "https://example.test/activate?user_code=ABCD-EFGH",
		"expires_in":                600, "interval": 1,
	})
}

func (f *fakeOAuth) handleSSORegister(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	var req map[string]any
	_ = json.Unmarshal(body, &req)
	if req["clientName"] != "meguri" || req["clientType"] != "public" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "bad client registration"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"clientId": "sso-client-1", "clientSecret": "sso-secret-1"})
}

// oauthTestServer wires a test server with the fake OAuth endpoints
// (all provider URLs point at the fake) and returns it + the fake.
func oauthTestServer(t *testing.T) (*Server, *fakeOAuth) {
	t.Helper()
	srv, _ := testServer(t)
	fake := newFakeOAuth(t)
	cfg := &OAuthFlowConfig{
		GoogleClientID:    "google-test-client",
		GitHubClientID:    "github-test-client",
		RedirectBase:      "http://localhost:8080",
		HTTP:              fake.srv.Client(),
		GitHubUserURL:     fake.baseURL + "/user/github",
		GoogleUserinfoURL: fake.baseURL + "/userinfo/google",
		TokenURLs: map[string]string{
			"claudecode":   fake.baseURL + "/token/claude",
			"gemini":       fake.baseURL + "/token/google",
			"githubmodels": fake.baseURL + "/token/github",
			"qwen":         fake.baseURL + "/token/qwen",
			"amazonq":      fake.baseURL + "/token/sso",
		},
		DeviceCodeURLs: map[string]string{
			"githubmodels": fake.baseURL + "/device/github",
			"qwen":         fake.baseURL + "/device/qwen",
		},
		SSOOIDCBase: fake.baseURL + "/sso",
	}
	srv.SetOAuthFlowConfig(cfg)
	return srv, fake
}

func oauthStart(t *testing.T, srv *Server, provider string) map[string]any {
	t.Helper()
	rec := doReq(t, srv, "127.0.0.1:1234", "POST", "/api/v3/oauth/start", `{"provider":"`+provider+`"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("oauth start %s: status = %d: %s", provider, rec.Code, rec.Body.String())
	}
	var out map[string]any
	if err := json.NewDecoder(rec.Body).Decode(&out); err != nil {
		t.Fatal(err)
	}
	return out
}

func oauthAccounts(t *testing.T, srv *Server) []map[string]any {
	t.Helper()
	rec := doReq(t, srv, "127.0.0.1:1234", "GET", "/api/v3/accounts", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("accounts: status = %d: %s", rec.Code, rec.Body.String())
	}
	var out struct {
		Accounts []map[string]any `json:"accounts"`
	}
	if err := json.NewDecoder(rec.Body).Decode(&out); err != nil {
		t.Fatal(err)
	}
	return out.Accounts
}

func doCallbackReq(t *testing.T, srv *Server, remote, rawURL string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest("GET", rawURL, nil)
	req.RemoteAddr = remote
	rec := httptest.NewRecorder()
	srv.OAuthCallbackHandler().ServeHTTP(rec, req)
	return rec
}

func TestOAuthFlowIDsAreRegistryIDs(t *testing.T) {
	// Regression: the flow table keys MUST be registry ids, not
	// meguri.yaml config names. "claude-code" / "github-models" /
	// "amazon-q" look right but do not exist in the registry, so a
	// login started under one of them would store an account no
	// provider could ever build. The dashboard sends registry ids.
	srv, _ := oauthTestServer(t)
	_ = srv
	for _, id := range []string{"claudecode", "gemini", "githubmodels", "qwen", "amazonq"} {
		if _, ok := oauthFlowFor(id); !ok {
			t.Fatalf("no OAuth flow for registry id %q", id)
		}
		meta := oauthProviderMeta(id)
		if meta.ID != id {
			t.Fatalf("oauthProviderMeta(%q) fell back to a bare name — %q is not a registry id", id, id)
		}
	}
	for _, id := range []string{"claude-code", "github-models", "amazon-q"} {
		if _, ok := oauthFlowFor(id); ok {
			t.Fatalf("OAuth flow keyed on config name %q — use the registry id instead", id)
		}
	}
}

func TestOAuthBrowserStartClaudeCode(t *testing.T) {
	srv, _ := oauthTestServer(t)
	out := oauthStart(t, srv, "claudecode")
	if out["login_via"] != "browser" {
		t.Fatalf("login_via = %v, want browser", out["login_via"])
	}
	authURL, _ := out["authorize_url"].(string)
	for _, want := range []string{
		"claude.ai/oauth/authorize", "code_challenge=", "code_challenge_method=S256",
		"state=", "redirect_uri=http%3A%2F%2Flocalhost%3A8080%2Foauth%2Fcallback",
	} {
		if !strings.Contains(authURL, want) {
			t.Fatalf("authorize_url %q lacks %q", authURL, want)
		}
	}
	if out["state"] == "" {
		t.Fatal("start returned no state")
	}
}

func TestOAuthBrowserCallbackCreatesAccount(t *testing.T) {
	srv, _ := oauthTestServer(t)
	out := oauthStart(t, srv, "claudecode")
	state, _ := out["state"].(string)

	// The browser returns to /oauth/callback: a success page and a
	// stored account named after the provider.
	rec := doCallbackReq(t, srv, "127.0.0.1:1234", "/oauth/callback?code=good-code&state="+state)
	if rec.Code != http.StatusOK {
		t.Fatalf("callback status = %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "Connected to claudecode") {
		t.Fatalf("callback page lacks success text: %s", rec.Body.String())
	}
	found := false
	for _, a := range oauthAccounts(t, srv) {
		if a["provider_id"] == "claudecode" && a["name"] == "Claude Code" {
			found = true
		}
	}
	if !found {
		t.Fatalf("no claude-code account after callback: %+v", oauthAccounts(t, srv))
	}

	// The state is single-use: replaying it fails.
	rec = doCallbackReq(t, srv, "127.0.0.1:1234", "/oauth/callback?code=good-code&state="+state)
	if rec.Code == http.StatusOK {
		t.Fatal("replayed state was accepted")
	}

	// The callback rejects non-loopback remotes (it creates an account).
	rec = doCallbackReq(t, srv, "192.168.1.5:1234", "/oauth/callback?code=good-code&state=x")
	if rec.Code != http.StatusForbidden {
		t.Fatalf("non-loopback callback status = %d, want 403", rec.Code)
	}
}

func TestOAuthPasteCallback(t *testing.T) {
	srv, _ := oauthTestServer(t)
	out := oauthStart(t, srv, "gemini")
	state, _ := out["state"].(string)
	authURL, _ := out["authorize_url"].(string)
	if !strings.Contains(authURL, "accounts.google.com") {
		t.Fatalf("gemini authorize_url %q lacks accounts.google.com", authURL)
	}

	// Paste the callback URL by hand (the fallback when the browser
	// does not return to localhost by itself).
	cb := "http://localhost:8080/oauth/callback?code=good-code&state=" + state
	rec := doReq(t, srv, "127.0.0.1:1234", "POST", "/api/v3/oauth/callback", `{"callback_url":"`+cb+`"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("paste callback status = %d: %s", rec.Code, rec.Body.String())
	}
	found := false
	for _, a := range oauthAccounts(t, srv) {
		if a["provider_id"] == "gemini" && a["email"] == "ayu@example.test" && a["name"] == "Ayu" {
			found = true
		}
	}
	if !found {
		t.Fatalf("no gemini account (Ayu) after paste callback: %+v", oauthAccounts(t, srv))
	}

	// A bad code fails honestly and stores nothing.
	out2 := oauthStart(t, srv, "gemini")
	state2, _ := out2["state"].(string)
	cb2 := "http://localhost:8080/oauth/callback?code=bad-code&state=" + state2
	rec = doReq(t, srv, "127.0.0.1:1234", "POST", "/api/v3/oauth/callback", `{"callback_url":"`+cb2+`"}`)
	if rec.Code == http.StatusOK {
		t.Fatal("bad code was accepted")
	}
}

func TestOAuthStartGeminiRequiresClientID(t *testing.T) {
	srv, fake := oauthTestServer(t)
	// Without a Google client id the start fails with setup help.
	srv.SetOAuthFlowConfig(&OAuthFlowConfig{HTTP: fake.srv.Client(), RedirectBase: "http://localhost:8080"})
	rec := doReq(t, srv, "127.0.0.1:1234", "POST", "/api/v3/oauth/start", `{"provider":"gemini"}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("gemini without client id: status = %d, want 400", rec.Code)
	}
	var body map[string]any
	_ = json.NewDecoder(rec.Body).Decode(&body)
	errObj, _ := body["error"].(map[string]any)
	if errObj["code"] != "oauth_not_configured" {
		t.Fatalf("error code = %v, want oauth_not_configured", errObj["code"])
	}
	if msg, _ := errObj["message"].(string); !strings.Contains(msg, "oauth_client_id") {
		t.Fatalf("error message lacks setup help: %q", msg)
	}
}

func TestOAuthStartHonestErrors(t *testing.T) {
	srv, _ := oauthTestServer(t)
	// API-key-only provider (no login URL at all).
	rec := doReq(t, srv, "127.0.0.1:1234", "POST", "/api/v3/oauth/start", `{"provider":"deepseek"}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("deepseek start: status = %d, want 400", rec.Code)
	}
	var body map[string]any
	_ = json.NewDecoder(rec.Body).Decode(&body)
	if errObj, _ := body["error"].(map[string]any); errObj["code"] != "api_key_only" {
		t.Fatalf("deepseek error code = %v, want api_key_only", errObj["code"])
	}
	// OAuth-labelled provider with a login URL but no wired flow:
	// honest oauth_not_configured (OpenAI's ChatGPT/Codex lane,
	// Azure's portal login).
	rec = doReq(t, srv, "127.0.0.1:1234", "POST", "/api/v3/oauth/start", `{"provider":"openai"}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("openai start: status = %d, want 400", rec.Code)
	}
	body = nil
	_ = json.NewDecoder(rec.Body).Decode(&body)
	if errObj, _ := body["error"].(map[string]any); errObj["code"] != "oauth_not_configured" {
		t.Fatalf("openai error code = %v, want oauth_not_configured", errObj["code"])
	}
	// OAuth-labelled provider with no wired flow: honest
	// oauth_not_configured (Azure has a login URL, no flow yet).
	rec = doReq(t, srv, "127.0.0.1:1234", "POST", "/api/v3/oauth/start", `{"provider":"azure"}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("azure start: status = %d, want 400", rec.Code)
	}
	body = nil
	_ = json.NewDecoder(rec.Body).Decode(&body)
	if errObj, _ := body["error"].(map[string]any); errObj["code"] != "oauth_not_configured" {
		t.Fatalf("azure error code = %v, want oauth_not_configured", errObj["code"])
	}
	// Unknown provider id.
	rec = doReq(t, srv, "127.0.0.1:1234", "POST", "/api/v3/oauth/start", `{"provider":"nosuch-provider"}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("unknown provider start: status = %d, want 400", rec.Code)
	}
}

func TestOAuthDeviceFlowGitHub(t *testing.T) {
	srv, _ := oauthTestServer(t)
	out := oauthStart(t, srv, "githubmodels")
	if out["login_via"] != "device" {
		t.Fatalf("login_via = %v, want device", out["login_via"])
	}
	if out["user_code"] != "ABCD-EFGH" {
		t.Fatalf("user_code = %v, want ABCD-EFGH", out["user_code"])
	}
	if out["verification_uri"] != "https://example.test/activate" {
		t.Fatalf("verification_uri = %v", out["verification_uri"])
	}
	session, _ := out["session_id"].(string)
	if session == "" {
		t.Fatal("no session_id")
	}

	// The QR renders without consuming the session.
	rec := doReq(t, srv, "127.0.0.1:1234", "GET", "/api/v3/oauth/device/qr?session="+session, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("qr status = %d: %s", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); ct != "image/png" {
		t.Fatalf("qr content type = %q, want image/png", ct)
	}
	if rec.Body.Len() == 0 {
		t.Fatal("qr body is empty")
	}

	// Two polls while the user has not authorized yet, then the
	// third completes and stores the GitHub account.
	poll := func() (int, map[string]any) {
		rec := doReq(t, srv, "127.0.0.1:1234", "POST", "/api/v3/oauth/device/poll", `{"session_id":"`+session+`"}`)
		var out map[string]any
		_ = json.NewDecoder(rec.Body).Decode(&out)
		return rec.Code, out
	}
	for i := 0; i < 2; i++ {
		code, out := poll()
		if code != http.StatusOK || out["status"] != "pending" {
			t.Fatalf("poll %d: status = %d %+v, want pending", i+1, code, out)
		}
	}
	code, out := poll()
	if code != http.StatusOK || out["status"] != "complete" {
		t.Fatalf("poll 3: status = %d %+v, want complete", code, out)
	}
	found := false
	for _, a := range oauthAccounts(t, srv) {
		if a["provider_id"] == "githubmodels" && a["name"] == "Octo" {
			found = true
		}
	}
	if !found {
		t.Fatalf("no github-models account (Octo) after device poll: %+v", oauthAccounts(t, srv))
	}

	// The session is gone after completion.
	code, _ = poll()
	if code != http.StatusNotFound {
		t.Fatalf("poll after completion: status = %d, want 404", code)
	}
}

func TestOAuthDeviceFlowQwenPKCE(t *testing.T) {
	srv, fake := oauthTestServer(t)
	out := oauthStart(t, srv, "qwen")
	if out["login_via"] != "device" {
		t.Fatalf("login_via = %v, want device", out["login_via"])
	}
	if out["risk_notice"] == nil || !strings.Contains(fmt.Sprint(out["risk_notice"]), "2026-04-15") {
		t.Fatalf("qwen start lacks the free-tier-discontinued note: %v", out["risk_notice"])
	}
	// The device-code request carried PKCE (S256) and the CLI's
	// "node" User-Agent (Qwen's WAF blocks Go's default UA).
	fake.mu.Lock()
	form := fake.forms["/device/qwen"]
	ua := fake.uas["/device/qwen"]
	fake.mu.Unlock()
	if form.Get("code_challenge") == "" || form.Get("code_challenge_method") != "S256" {
		t.Fatalf("qwen device request lacks PKCE challenge: %v", form)
	}
	if ua != "node" {
		t.Fatalf("qwen device request User-Agent = %q, want node", ua)
	}
	if form.Get("client_id") != "f0304373b74a44d2b584a3fb70ca9e56" {
		t.Fatalf("qwen client_id = %q, want the public qwen-code client", form.Get("client_id"))
	}
	session, _ := out["session_id"].(string)
	for i := 0; i < 3; i++ {
		rec := doReq(t, srv, "127.0.0.1:1234", "POST", "/api/v3/oauth/device/poll", `{"session_id":"`+session+`"}`)
		var body map[string]any
		_ = json.NewDecoder(rec.Body).Decode(&body)
		if i < 2 && body["status"] != "pending" {
			t.Fatalf("qwen poll %d: %+v, want pending", i+1, body)
		}
		if i == 2 && body["status"] != "complete" {
			t.Fatalf("qwen poll 3: %+v, want complete", body)
		}
	}
	found := false
	for _, a := range oauthAccounts(t, srv) {
		if a["provider_id"] == "qwen" && a["name"] == "Qwen" {
			found = true
		}
	}
	if !found {
		t.Fatalf("no qwen account after device poll: %+v", oauthAccounts(t, srv))
	}
}

func TestOAuthDeviceFlowAmazonQ(t *testing.T) {
	srv, fake := oauthTestServer(t)
	out := oauthStart(t, srv, "amazonq")
	if out["login_via"] != "device" {
		t.Fatalf("login_via = %v, want device", out["login_via"])
	}
	// The SSO client was registered, and the device request carried
	// the client id/secret + start URL as JSON (camelCase).
	fake.mu.Lock()
	form := fake.forms["/sso/device_authorization"]
	fake.mu.Unlock()
	if form.Get("clientId") != "sso-client-1" || form.Get("clientSecret") != "sso-secret-1" {
		t.Fatalf("sso device request lacks registered client: %v", form)
	}
	if form.Get("startUrl") != "https://view.awsapps.com/start" {
		t.Fatalf("sso device request lacks startUrl: %v", form)
	}
	if out["risk_notice"] == nil || !strings.Contains(fmt.Sprint(out["risk_notice"]), "no refresh token") {
		t.Fatalf("amazon-q start lacks the no-refresh note: %v", out["risk_notice"])
	}
	session, _ := out["session_id"].(string)
	for i := 0; i < 3; i++ {
		rec := doReq(t, srv, "127.0.0.1:1234", "POST", "/api/v3/oauth/device/poll", `{"session_id":"`+session+`"}`)
		var body map[string]any
		_ = json.NewDecoder(rec.Body).Decode(&body)
		if i < 2 && body["status"] != "pending" {
			t.Fatalf("amazon-q poll %d: %+v, want pending", i+1, body)
		}
		if i == 2 && body["status"] != "complete" {
			t.Fatalf("amazon-q poll 3: %+v, want complete", body)
		}
	}
	found := false
	for _, a := range oauthAccounts(t, srv) {
		if a["provider_id"] == "amazonq" && a["name"] == "Amazon Q (Builder ID)" {
			found = true
		}
	}
	if !found {
		t.Fatalf("no amazon-q account after device poll: %+v", oauthAccounts(t, srv))
	}
}

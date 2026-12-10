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
	t        *testing.T
	mu       sync.Mutex
	polls    map[string]int
	forms    map[string]url.Values // recorded device-code request forms, by path
	uas      map[string]string     // recorded User-Agent headers, by path
	mintAuth string                // recorded Authorization on the Muse key mint
	mintVer  string                // recorded x-api-version on the Muse key mint
	srv      *httptest.Server
	baseURL  string
}

func newFakeOAuth(t *testing.T) *fakeOAuth {
	t.Helper()
	f := &fakeOAuth{t: t, polls: map[string]int{}, forms: map[string]url.Values{}, uas: map[string]string{}}
	mux := http.NewServeMux()
	mux.HandleFunc("/token/", f.handleToken)
	mux.HandleFunc("/device/", f.handleDeviceCode)
	mux.HandleFunc("/sso/device_authorization", f.handleDeviceCode)
	mux.HandleFunc("/sso/client/register", f.handleSSORegister)
	mux.HandleFunc("/keys/openrouter", f.handleOpenRouterKeys)
	mux.HandleFunc("/muse/key", f.handleMuseKey)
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
		// Muse's device flow returns an identity token, not a
		// chat credential (the chat key is minted from it).
		if code == "dc-muse" {
			writeJSON(w, http.StatusOK, map[string]any{"access_token": "identity-token-1", "token_type": "Bearer", "expires_in": 3600})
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

// handleOpenRouterKeys answers the OpenRouter key exchange: the
// PKCE code becomes a long-lived API key.
func (f *fakeOAuth) handleOpenRouterKeys(w http.ResponseWriter, r *http.Request) {
	var req map[string]string
	_ = json.NewDecoder(r.Body).Decode(&req)
	if req["code"] != "good-code" || req["code_verifier"] == "" || req["code_challenge_method"] != "S256" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_grant"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"key": "sk-or-test-key"})
}

// handleMuseKey answers the Meta key mint: the identity token
// becomes a ~24h LLM|... chat key.
func (f *fakeOAuth) handleMuseKey(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	f.mintAuth = r.Header.Get("Authorization")
	f.mintVer = r.Header.Get("x-api-version")
	f.mu.Unlock()
	if r.Header.Get("Authorization") != "Bearer identity-token-1" {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "unauthorized"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"api_key": "LLM|minted-test-key"})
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
	// GitHub answers 404 for an OAuth App client id that does not
	// exist: the handler must turn that into a named fix, not a
	// bare upstream body.
	if strings.HasSuffix(r.URL.Path, "/github") && r.Form.Get("client_id") == "bad-gh-app" {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "Not Found"})
		return
	}
	code := "dc-github"
	if strings.HasSuffix(r.URL.Path, "/qwen") {
		code = "dc-qwen"
	}
	if strings.HasSuffix(r.URL.Path, "/muse") {
		code = "dc-muse"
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
			"muse":         fake.baseURL + "/token/muse",
			"openrouter":   fake.baseURL + "/keys/openrouter",
		},
		DeviceCodeURLs: map[string]string{
			"githubmodels": fake.baseURL + "/device/github",
			"qwen":         fake.baseURL + "/device/qwen",
			"muse":         fake.baseURL + "/device/muse",
		},
		SSOOIDCBase: fake.baseURL + "/sso",
		MuseKeyURL:  fake.baseURL + "/muse/key",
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
	for _, id := range []string{"claudecode", "gemini", "githubmodels", "qwen", "amazonq", "muse", "openrouter"} {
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
	// B09: OpenAI and Azure are API-key only now (their login-URL
	// labels were removed because no flow is wired, so no Sign In
	// button can lead to a guaranteed failure): honest api_key_only.
	for _, provider := range []string{"openai", "azure"} {
		rec = doReq(t, srv, "127.0.0.1:1234", "POST", "/api/v3/oauth/start", `{"provider":"`+provider+`"}`)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("%s start: status = %d, want 400", provider, rec.Code)
		}
		body = nil
		_ = json.NewDecoder(rec.Body).Decode(&body)
		if errObj, _ := body["error"].(map[string]any); errObj["code"] != "api_key_only" {
			t.Fatalf("%s error code = %v, want api_key_only", provider, errObj["code"])
		}
	}
	// Antigravity is disabled by design (not API-key only): the
	// error says so and names the reason.
	rec = doReq(t, srv, "127.0.0.1:1234", "POST", "/api/v3/oauth/start", `{"provider":"antigravity"}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("antigravity start: status = %d, want 400", rec.Code)
	}
	body = nil
	_ = json.NewDecoder(rec.Body).Decode(&body)
	if errObj, _ := body["error"].(map[string]any); errObj["code"] != "provider_disabled" {
		t.Fatalf("antigravity error code = %v, want provider_disabled", errObj["code"])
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

func TestOAuthDeviceFlowMuse(t *testing.T) {
	srv, fake := oauthTestServer(t)
	out := oauthStart(t, srv, "muse")
	if out["login_via"] != "device" {
		t.Fatalf("login_via = %v, want device", out["login_via"])
	}
	if out["user_code"] != "ABCD-EFGH" {
		t.Fatalf("user_code = %v, want ABCD-EFGH", out["user_code"])
	}
	if out["risk_notice"] == nil || !strings.Contains(fmt.Sprint(out["risk_notice"]), "24 hours") {
		t.Fatalf("muse start lacks the ~24h key note: %v", out["risk_notice"])
	}
	// The device-code request went to Meta with the public client.
	fake.mu.Lock()
	form := fake.forms["/device/muse"]
	fake.mu.Unlock()
	if form.Get("client_id") != "1031625952748946" {
		t.Fatalf("muse device request client_id = %q, want the Meta public client", form.Get("client_id"))
	}
	if form.Get("scope") != "" {
		t.Fatalf("muse device request carries a scope %q — Meta's endpoint takes only client_id", form.Get("scope"))
	}
	session, _ := out["session_id"].(string)
	for i := 0; i < 3; i++ {
		rec := doReq(t, srv, "127.0.0.1:1234", "POST", "/api/v3/oauth/device/poll", `{"session_id":"`+session+`"}`)
		var body map[string]any
		_ = json.NewDecoder(rec.Body).Decode(&body)
		if i < 2 && body["status"] != "pending" {
			t.Fatalf("muse poll %d: %+v, want pending", i+1, body)
		}
		if i == 2 && body["status"] != "complete" {
			t.Fatalf("muse poll 3: %+v, want complete", body)
		}
	}
	// The key was minted with the identity token as Bearer.
	fake.mu.Lock()
	mintAuth, mintVer := fake.mintAuth, fake.mintVer
	fake.mu.Unlock()
	if mintAuth != "Bearer identity-token-1" {
		t.Fatalf("mint Authorization = %q, want Bearer identity-token-1", mintAuth)
	}
	if mintVer != "1.0.0" {
		t.Fatalf("mint x-api-version = %q, want 1.0.0", mintVer)
	}
	found := false
	for _, a := range oauthAccounts(t, srv) {
		if a["provider_id"] == "muse" && a["name"] == "Muse AI (Meta Account)" {
			found = true
		}
	}
	if !found {
		t.Fatalf("no muse account after device poll: %+v", oauthAccounts(t, srv))
	}
}

func TestOAuthBrowserOpenRouter(t *testing.T) {
	srv, _ := oauthTestServer(t)
	out := oauthStart(t, srv, "openrouter")
	if out["login_via"] != "browser" {
		t.Fatalf("login_via = %v, want browser", out["login_via"])
	}
	authURL, _ := out["authorize_url"].(string)
	for _, want := range []string{
		"openrouter.ai/auth", "callback_url=http%3A%2F%2Flocalhost%3A8080%2Foauth%2Fcallback",
		"code_challenge=", "code_challenge_method=S256",
	} {
		if !strings.Contains(authURL, want) {
			t.Fatalf("authorize_url %q lacks %q", authURL, want)
		}
	}
	if strings.Contains(authURL, "client_id=") || strings.Contains(authURL, "state=") {
		t.Fatalf("openrouter authorize_url must carry no client_id/state: %q", authURL)
	}
	if out["paste_code"] != true {
		t.Fatalf("start lacks paste_code=true: %v", out)
	}

	// The callback carries only ?code= (no state): the GET handler
	// completes the login from the provider-keyed pending login.
	rec := doCallbackReq(t, srv, "127.0.0.1:1234", "/oauth/callback?code=good-code")
	if rec.Code != http.StatusOK {
		t.Fatalf("stateless callback status = %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "Connected to openrouter") {
		t.Fatalf("callback page lacks success text: %s", rec.Body.String())
	}
	found := false
	for _, a := range oauthAccounts(t, srv) {
		// The exchange yields a long-lived API key, stored as an
		// API-key account — not an OAuth account.
		if a["provider_id"] == "openrouter" && a["name"] == "OpenRouter" && a["auth_kind"] == "api_key" {
			found = true
		}
	}
	if !found {
		t.Fatalf("no openrouter API-key account after callback: %+v", oauthAccounts(t, srv))
	}

	// The paste-code path: a second login, completed by posting a
	// bare code + provider instead of a callback URL.
	out2 := oauthStart(t, srv, "openrouter")
	_ = out2
	rec = doReq(t, srv, "127.0.0.1:1234", "POST", "/api/v3/oauth/callback", `{"provider":"openrouter","code":"good-code"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("paste-code callback status = %d: %s", rec.Code, rec.Body.String())
	}

	// A bad code fails honestly and stores nothing more.
	_ = oauthStart(t, srv, "openrouter")
	rec = doReq(t, srv, "127.0.0.1:1234", "POST", "/api/v3/oauth/callback", `{"provider":"openrouter","code":"bad-code"}`)
	if rec.Code == http.StatusOK {
		t.Fatal("bad openrouter code was accepted")
	}
}

func TestOAuthSetupEndpoints(t *testing.T) {
	srv, fake := oauthTestServer(t)
	// Unknown provider / empty client id are rejected.
	for _, body := range []string{
		`{"provider":"openai","client_id":"x"}`,
		`{"provider":"gemini","client_id":""}`,
	} {
		rec := doReq(t, srv, "127.0.0.1:1234", "POST", "/api/v3/oauth/setup", body)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("setup %s: status = %d, want 400", body, rec.Code)
		}
	}
	// Save a Gemini BYO client from the dashboard (secret included).
	rec := doReq(t, srv, "127.0.0.1:1234", "POST", "/api/v3/oauth/setup", `{"provider":"gemini","client_id":"ui-client-1","client_secret":"ui-secret-1"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("setup save status = %d: %s", rec.Code, rec.Body.String())
	}
	// The GET reports the id, never the secret.
	rec = doReq(t, srv, "127.0.0.1:1234", "GET", "/api/v3/oauth/setup?provider=gemini", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("setup get status = %d: %s", rec.Code, rec.Body.String())
	}
	var got map[string]any
	_ = json.NewDecoder(rec.Body).Decode(&got)
	if got["configured"] != true || got["client_id"] != "ui-client-1" {
		t.Fatalf("setup get = %v, want configured ui-client-1", got)
	}
	if _, hasSecret := got["client_secret"]; hasSecret {
		t.Fatalf("setup get leaks the client secret: %v", got)
	}
	// With the yaml client id cleared, the dashboard-saved client
	// is what the Gemini start uses (DB fallback, no restart).
	srv.SetOAuthFlowConfig(&OAuthFlowConfig{HTTP: fake.srv.Client(), RedirectBase: "http://localhost:8080"})
	out := oauthStart(t, srv, "gemini")
	authURL, _ := out["authorize_url"].(string)
	if !strings.Contains(authURL, "client_id=ui-client-1") {
		t.Fatalf("gemini authorize_url %q lacks the dashboard-saved client id", authURL)
	}
}

func TestOAuthDeviceStartGitHubBadClientID(t *testing.T) {
	srv, _ := oauthTestServer(t)
	rec := doReq(t, srv, "127.0.0.1:1234", "POST", "/api/v3/oauth/setup", `{"provider":"githubmodels","client_id":"bad-gh-app"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("setup save status = %d: %s", rec.Code, rec.Body.String())
	}
	rec = doReq(t, srv, "127.0.0.1:1234", "POST", "/api/v3/oauth/start", `{"provider":"githubmodels"}`)
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("start status = %d, want 502: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "GitHub rejected the OAuth App client id") {
		t.Fatalf("start error lacks the client-id hint: %s", rec.Body.String())
	}
}

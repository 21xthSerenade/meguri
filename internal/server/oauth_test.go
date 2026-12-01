package server

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/21xthSerenade/meguri/internal/config"
	"github.com/21xthSerenade/meguri/internal/oauth"
	"github.com/21xthSerenade/meguri/internal/provider"
	"github.com/21xthSerenade/meguri/internal/router"
	"github.com/21xthSerenade/meguri/internal/store"
	"github.com/21xthSerenade/meguri/internal/ui"
)

// mockTokenEndpoint pretends to be a provider's OAuth token endpoint.
// It answers a fixed token for the code "good-code" and fails otherwise.
func mockTokenEndpoint(t *testing.T) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		if r.Form.Get("grant_type") == "authorization_code" && r.Form.Get("code") != "good-code" {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":"invalid_grant"}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"access_token":"access-1","refresh_token":"refresh-1","expires_in":3600,"token_type":"Bearer","scope":"user:profile user:inference"}`))
	}))
}

// oauthTestServer builds a server with an oauth store wired in and the
// token/userinfo endpoints pointed at local mocks, so the whole login
// flow runs without touching the real providers. It returns the live
// server, the *Server (for reload assertions), and the store.
func oauthTestServer(t *testing.T, cfgYAML string) (*httptest.Server, *Server, *oauth.Store) {
	t.Helper()
	tokenSrv := mockTokenEndpoint(t)
	t.Cleanup(tokenSrv.Close)
	userinfoSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer access-1" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"email":"tester@gmail.com","name":"Tester"}`))
	}))
	t.Cleanup(userinfoSrv.Close)

	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "meguri.yaml")
	if err := os.WriteFile(cfgPath, []byte(cfgYAML), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.New(filepath.Join(dir, "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	oauthStore, err := oauth.New(filepath.Join(dir, "oauth.json"))
	if err != nil {
		t.Fatal(err)
	}
	p := provider.NewOpenAI("mock", "http://127.0.0.1:1", []string{"sk-test"}, []string{"mock-model"})
	rt := router.New([]provider.Provider{p}, cfg.Router.Order, cfg.Router.Aliases)
	srv := New(rt, st, cfg, cfgPath, func(*config.Config) error { return nil }, ui.FS)
	srv.SetOAuth(oauthStore, func() error { return nil })
	srv.tokenURLs = map[string]string{
		"claude-code": tokenSrv.URL,
		"gemini":      tokenSrv.URL,
	}
	srv.userinfoURL = userinfoSrv.URL
	return httptest.NewServer(srv.Handler()), srv, oauthStore
}

func get(t *testing.T, url string) (int, []byte) {
	t.Helper()
	resp, err := http.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, raw
}

const oauthTestConfig = `version: 1
listen: ":18080"
providers:
  - name: mock
    type: openai
    base_url: http://127.0.0.1:1
    keys: [sk-test]
    models: [mock-model]
  - name: claude-code
    type: claude-code
    kind: oauth
    base_url: https://api.anthropic.com
  - name: gemini
    type: gemini
    kind: oauth
    base_url: https://generativelanguage.googleapis.com/v1beta/openai/
    oauth_client_id: test-client-id.apps.googleusercontent.com
    discover: true
router:
  order: [mock, claude-code, gemini]
  aliases:
    auto: [mock]
`

func TestOAuthStartClaudeCode(t *testing.T) {
	srv, _, _ := oauthTestServer(t, oauthTestConfig)
	code, raw := postJSON(t, srv.URL+"/api/oauth/start", `{"provider":"claude-code"}`)
	if code != http.StatusOK {
		t.Fatalf("start: %d %s", code, raw)
	}
	var out struct {
		AuthURL  string `json:"auth_url"`
		State    string `json:"state"`
		Provider string `json:"provider"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(out.AuthURL)
	if err != nil {
		t.Fatal(err)
	}
	if u.Host != "claude.ai" || !strings.HasPrefix(u.Path, "/oauth/authorize") {
		t.Fatalf("auth_url = %q", out.AuthURL)
	}
	q := u.Query()
	if q.Get("client_id") != oauth.ClaudeCodeClientID || q.Get("code_challenge_method") != "S256" ||
		q.Get("code_challenge") == "" || q.Get("state") != out.State ||
		q.Get("redirect_uri") != "http://localhost:18080/callback" {
		t.Fatalf("auth params = %v", q)
	}
	if out.Provider != "claude-code" || out.State == "" {
		t.Fatalf("start = %+v", out)
	}
}

func TestOAuthStartGeminiNeedsClientID(t *testing.T) {
	cfgNoClient := strings.Replace(oauthTestConfig, "    oauth_client_id: test-client-id.apps.googleusercontent.com\n", "", 1)
	srv, _, _ := oauthTestServer(t, cfgNoClient)
	code, raw := postJSON(t, srv.URL+"/api/oauth/start", `{"provider":"gemini"}`)
	if code != http.StatusBadRequest {
		t.Fatalf("start without client id: %d %s", code, raw)
	}
	if !strings.Contains(string(raw), "oauth_client_id") {
		t.Fatalf("error does not mention oauth_client_id: %s", raw)
	}
}

func TestOAuthStartBadProvider(t *testing.T) {
	srv, _, _ := oauthTestServer(t, oauthTestConfig)
	code, _ := postJSON(t, srv.URL+"/api/oauth/start", `{"provider":"groq"}`)
	if code != http.StatusBadRequest {
		t.Fatalf("start groq: %d", code)
	}
}

// startLogin runs /api/oauth/start and returns the state it issued.
func startLogin(t *testing.T, baseURL, providerName string) string {
	t.Helper()
	code, raw := postJSON(t, baseURL+"/api/oauth/start", fmt.Sprintf(`{"provider":%q}`, providerName))
	if code != http.StatusOK {
		t.Fatalf("start %s: %d %s", providerName, code, raw)
	}
	var out struct {
		State string `json:"state"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	return out.State
}

func TestOAuthCallbackFlowClaudeCode(t *testing.T) {
	srv, _, store := oauthTestServer(t, oauthTestConfig)
	state := startLogin(t, srv.URL, "claude-code")

	// The browser comes back from claude.ai with code + state.
	code, raw := get(t, srv.URL+"/callback?code=good-code&state="+state)
	if code != http.StatusOK {
		t.Fatalf("callback: %d %s", code, raw)
	}
	if !strings.Contains(string(raw), "Connected") {
		t.Fatalf("callback page = %s", raw)
	}
	// The connection is stored with real tokens…
	conns := store.Connections("claude-code")
	if len(conns) != 1 || conns[0].Account != "Claude.ai account" || conns[0].AccessToken != "access-1" || conns[0].RefreshToken != "refresh-1" {
		t.Fatalf("stored = %+v", conns)
	}
	// …but the dashboard list strips them.
	code, raw = get(t, srv.URL+"/api/oauth")
	if code != http.StatusOK {
		t.Fatalf("list: %d %s", code, raw)
	}
	var list []struct {
		Provider    string `json:"provider"`
		Connections []struct {
			Account     string `json:"account"`
			AccessToken string `json:"access_token"`
		} `json:"connections"`
	}
	if err := json.Unmarshal(raw, &list); err != nil {
		t.Fatal(err)
	}
	var found bool
	for _, entry := range list {
		if entry.Provider == "claude-code" && len(entry.Connections) == 1 {
			found = true
			if entry.Connections[0].AccessToken != "" || entry.Connections[0].Account != "Claude.ai account" {
				t.Fatalf("listed connection = %+v", entry.Connections[0])
			}
		}
	}
	if !found {
		t.Fatalf("list = %s", raw)
	}
}

func TestOAuthCallbackBadState(t *testing.T) {
	srv, _, _ := oauthTestServer(t, oauthTestConfig)
	// No login was started: the state is unknown, so the callback must
	// fail instead of exchanging a code it never asked for.
	code, raw := get(t, srv.URL+"/callback?code=good-code&state=no-such-state")
	if code != http.StatusBadRequest {
		t.Fatalf("callback with bad state: %d %s", code, raw)
	}
	if !strings.Contains(string(raw), "unknown") {
		t.Fatalf("callback page = %s", raw)
	}
}

func TestOAuthCallbackBadCode(t *testing.T) {
	srv, _, store := oauthTestServer(t, oauthTestConfig)
	state := startLogin(t, srv.URL, "claude-code")
	code, raw := get(t, srv.URL+"/callback?code=bad-code&state="+state)
	if code != http.StatusBadRequest {
		t.Fatalf("callback with bad code: %d %s", code, raw)
	}
	if store.HasConnection("claude-code") {
		t.Fatal("bad code must not store a connection")
	}
}

func TestOAuthExchangeManualPaste(t *testing.T) {
	srv, _, store := oauthTestServer(t, oauthTestConfig)
	state := startLogin(t, srv.URL, "gemini")
	// The user pastes the callback URL from the browser address bar.
	cb := "http://localhost:18080/callback?code=good-code&state=" + state
	code, raw := postJSON(t, srv.URL+"/api/oauth/exchange", fmt.Sprintf(`{"callback_url":%q}`, cb))
	if code != http.StatusOK {
		t.Fatalf("exchange: %d %s", code, raw)
	}
	var out struct {
		OK         bool `json:"ok"`
		Connection struct {
			Account string `json:"account"`
		} `json:"connection"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	if !out.OK || out.Connection.Account != "tester@gmail.com" {
		t.Fatalf("exchange = %s", raw)
	}
	if !store.HasConnection("gemini") {
		t.Fatal("gemini connection not stored")
	}
}

func TestOAuthExchangeBadURL(t *testing.T) {
	srv, _, _ := oauthTestServer(t, oauthTestConfig)
	code, _ := postJSON(t, srv.URL+"/api/oauth/exchange", `{"callback_url":"http://localhost:18080/callback?code=only-code"}`)
	if code != http.StatusBadRequest {
		t.Fatalf("exchange with a bad URL: %d", code)
	}
}

func TestOAuthDisconnect(t *testing.T) {
	srv, _, store := oauthTestServer(t, oauthTestConfig)
	state := startLogin(t, srv.URL, "claude-code")
	if code, _ := get(t, srv.URL+"/callback?code=good-code&state="+state); code != http.StatusOK {
		t.Fatalf("callback: %d", code)
	}
	code, raw := postJSON(t, srv.URL+"/api/oauth/disconnect", `{"provider":"claude-code","account":"Claude.ai account"}`)
	if code != http.StatusOK {
		t.Fatalf("disconnect: %d %s", code, raw)
	}
	if store.HasConnection("claude-code") {
		t.Fatal("connection still stored after disconnect")
	}
	// Disconnecting again: not found.
	code, _ = postJSON(t, srv.URL+"/api/oauth/disconnect", `{"provider":"claude-code","account":"Claude.ai account"}`)
	if code != http.StatusNotFound {
		t.Fatalf("second disconnect: %d", code)
	}
}

func TestOAuthRoundRobinAndModels(t *testing.T) {
	srv, _, store := oauthTestServer(t, oauthTestConfig)
	code, _ := postJSON(t, srv.URL+"/api/oauth/round-robin", `{"provider":"claude-code","enabled":true}`)
	if code != http.StatusOK {
		t.Fatalf("round-robin: %d", code)
	}
	if !store.RoundRobin("claude-code") {
		t.Fatal("round-robin not set")
	}
	code, _ = postJSON(t, srv.URL+"/api/oauth/models", `{"provider":"claude-code","disabled":["cc/claude-opus-5"]}`)
	if code != http.StatusOK {
		t.Fatalf("models: %d", code)
	}
	if got := store.Disabled("claude-code"); len(got) != 1 || got[0] != "cc/claude-opus-5" {
		t.Fatalf("disabled = %v", got)
	}
}

func TestProvidersStatus(t *testing.T) {
	// A provider whose discovery failed with 401, one with no keys,
	// and claude-code with no connection.
	upstream401 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":{"message":"invalid api key"}}`))
	}))
	defer upstream401.Close()

	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "meguri.yaml")
	cfgYAML := fmt.Sprintf(`version: 1
listen: ":18080"
providers:
  - name: badkey
    type: openai
    base_url: %s
    keys: [sk-bad-key]
    models: []
    discover: true
  - name: empty
    type: openai
    base_url: http://127.0.0.1:1
    keys: []
    models: []
  - name: claude-code
    type: claude-code
    kind: oauth
    base_url: https://api.anthropic.com
router:
  order: [badkey, empty, claude-code]
  aliases:
    auto: [badkey]
`, upstream401.URL)
	if err := os.WriteFile(cfgPath, []byte(cfgYAML), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.New(filepath.Join(dir, "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	bad := provider.NewOpenAI("badkey", upstream401.URL, []string{"sk-bad-key"}, nil)
	if _, err := bad.DiscoverModels(context.Background()); err == nil {
		t.Fatal("expected discovery to fail with 401")
	}
	rt := router.New([]provider.Provider{bad}, cfg.Router.Order, cfg.Router.Aliases)
	srv := New(rt, st, cfg, cfgPath, func(*config.Config) error { return nil }, ui.FS)
	oauthStore, err := oauth.New(filepath.Join(dir, "oauth.json"))
	if err != nil {
		t.Fatal(err)
	}
	srv.SetOAuth(oauthStore, nil)
	live := httptest.NewServer(srv.Handler())
	defer live.Close()

	code, raw := get(t, live.URL+"/api/providers")
	if code != http.StatusOK {
		t.Fatalf("providers: %d %s", code, raw)
	}
	var out []struct {
		Name   string `json:"name"`
		Status string `json:"status"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	byName := map[string]string{}
	for _, p := range out {
		byName[p.Name] = p.Status
	}
	if byName["badkey"] != "key-rejected" {
		t.Fatalf("badkey status = %q, want key-rejected (got %s)", byName["badkey"], raw)
	}
	if byName["empty"] != "no-key" {
		t.Fatalf("empty status = %q, want no-key", byName["empty"])
	}
	if byName["claude-code"] != "no-connection" {
		t.Fatalf("claude-code status = %q, want no-connection", byName["claude-code"])
	}
}

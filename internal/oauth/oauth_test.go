package oauth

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
	"time"
)

func TestPKCE(t *testing.T) {
	pkce, err := NewPKCE()
	if err != nil {
		t.Fatalf("NewPKCE: %v", err)
	}
	if len(pkce.Verifier) < 43 || len(pkce.Verifier) > 128 {
		t.Fatalf("verifier len = %d", len(pkce.Verifier))
	}
	if pkce.Challenge != Challenge(pkce.Verifier) {
		t.Fatal("challenge is not SHA256(verifier)")
	}
	// Known vector: challenge("dBjftJeZ4CVP-mB92K27uhbUJU1p1r_wW1gFWFOEjXk")
	// is "E9Melhoa2OwvFrEMTJguCHaoeK1t8URWbuGJSstw-cM" (RFC 7636).
	if got := Challenge("dBjftJeZ4CVP-mB92K27uhbUJU1p1r_wW1gFWFOEjXk"); got != "E9Melhoa2OwvFrEMTJguCHaoeK1t8URWbuGJSstw-cM" {
		t.Fatalf("RFC 7636 vector: got %q", got)
	}
	if pkce.State == "" {
		t.Fatal("empty state")
	}
}

func TestAuthURLs(t *testing.T) {
	pkce := PKCE{Verifier: "v", Challenge: "c", State: "s"}
	u, err := url.Parse(ClaudeCodeAuthURL("http://localhost:8080/callback", pkce))
	if err != nil {
		t.Fatal(err)
	}
	q := u.Query()
	if q.Get("client_id") != ClaudeCodeClientID || q.Get("response_type") != "code" ||
		q.Get("code_challenge_method") != "S256" || q.Get("code_challenge") != "c" ||
		q.Get("state") != "s" || q.Get("redirect_uri") != "http://localhost:8080/callback" {
		t.Fatalf("claude auth URL params = %v", q)
	}
	if !strings.Contains(q.Get("scope"), "user:inference") {
		t.Fatalf("claude scope = %q", q.Get("scope"))
	}
	u, err = url.Parse(GoogleAuthURL("my-client-id", "http://localhost:8080/callback", pkce))
	if err != nil {
		t.Fatal(err)
	}
	q = u.Query()
	if q.Get("client_id") != "my-client-id" || q.Get("access_type") != "offline" || q.Get("prompt") != "consent" {
		t.Fatalf("google auth URL params = %v", q)
	}
}

func TestParseCallbackURL(t *testing.T) {
	code, state, err := ParseCallbackURL("http://localhost:8080/callback?code=abc123&state=xyz")
	if err != nil || code != "abc123" || state != "xyz" {
		t.Fatalf("parse = %q %q %v", code, state, err)
	}
	if _, _, err := ParseCallbackURL("http://localhost:8080/callback?code=only-code"); err == nil {
		t.Fatal("expected error without state")
	}
	if _, _, err := ParseCallbackURL("not a url ::"); err == nil {
		t.Fatal("expected error for a bad URL")
	}
}

// mockTokenServer pretends to be a provider token endpoint: it records
// the form it saw and answers with rotating tokens.
type mockTokenServer struct {
	t         *testing.T
	lastForm  url.Values
	refreshes int
}

func (m *mockTokenServer) handler(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	m.lastForm = r.Form
	if r.Form.Get("grant_type") == "authorization_code" && r.Form.Get("code") != "good-code" {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":"invalid_grant"}`))
		return
	}
	if r.Form.Get("grant_type") == "refresh_token" {
		m.refreshes++
	}
	n := m.refreshes + 1
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"access_token":  "access-" + itoa(n),
		"refresh_token": "refresh-" + itoa(n),
		"expires_in":    3600,
		"token_type":    "Bearer",
	})
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b []byte
	for n > 0 {
		b = append([]byte{byte('0' + n%10)}, b...)
		n /= 10
	}
	return string(b)
}

func TestTokenClientExchangeAndRefresh(t *testing.T) {
	m := &mockTokenServer{t: t}
	srv := httptest.NewServer(http.HandlerFunc(m.handler))
	defer srv.Close()

	tc := &TokenClient{TokenURL: srv.URL, ClientID: "cid", HTTP: srv.Client()}
	resp, err := tc.ExchangeCode(context.Background(), "good-code", "verifier", "http://localhost:8080/callback")
	if err != nil {
		t.Fatalf("ExchangeCode: %v", err)
	}
	if resp.AccessToken != "access-1" || resp.RefreshToken != "refresh-1" || resp.ExpiresIn != 3600 {
		t.Fatalf("exchange = %+v", resp)
	}
	if m.lastForm.Get("code_verifier") != "verifier" || m.lastForm.Get("client_id") != "cid" {
		t.Fatalf("exchange form = %v", m.lastForm)
	}
	if _, err := tc.ExchangeCode(context.Background(), "bad-code", "verifier", "http://localhost:8080/callback"); err == nil {
		t.Fatal("expected error for a bad code")
	}
	resp, err = tc.Refresh(context.Background(), "refresh-1")
	if err != nil {
		t.Fatalf("Refresh: %v", err)
	}
	if resp.AccessToken != "access-2" || resp.RefreshToken != "refresh-2" {
		t.Fatalf("refresh = %+v", resp)
	}
}

func TestStoreRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "oauth.json")
	s, err := New(path)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if s.HasConnection("claude-code") {
		t.Fatal("fresh store must have no connections")
	}
	now := time.Now()
	if err := s.Add(Connection{
		Provider: "claude-code", Account: "a@example.com",
		AccessToken: "tok-1", RefreshToken: "ref-1",
		ExpiresAt: now.Add(time.Hour),
	}); err != nil {
		t.Fatalf("Add: %v", err)
	}
	if !s.HasConnection("claude-code") {
		t.Fatal("HasConnection after Add")
	}
	// PublicConnections blanks tokens; Connections keeps them.
	pub := s.PublicConnections("claude-code")
	if len(pub) != 1 || pub[0].AccessToken != "" || pub[0].RefreshToken != "" || pub[0].Account != "a@example.com" {
		t.Fatalf("public = %+v", pub)
	}
	if got := s.Connections("claude-code"); len(got) != 1 || got[0].AccessToken != "tok-1" {
		t.Fatalf("connections = %+v", got)
	}
	// Reload from disk: the file is the source of truth.
	s2, err := New(path)
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	if got := s2.Connections("claude-code"); len(got) != 1 || got[0].Account != "a@example.com" {
		t.Fatalf("reloaded = %+v", got)
	}
	// Remove, then nothing is left.
	removed, err := s2.Remove("claude-code", "a@example.com")
	if err != nil || !removed {
		t.Fatalf("Remove = %v, %v", removed, err)
	}
	if s2.HasConnection("claude-code") {
		t.Fatal("connection still there after Remove")
	}
	removed, err = s2.Remove("claude-code", "a@example.com")
	if err != nil || removed {
		t.Fatalf("second Remove = %v, %v", removed, err)
	}
}

func TestStoreAccessTokenRefresh(t *testing.T) {
	m := &mockTokenServer{t: t}
	srv := httptest.NewServer(http.HandlerFunc(m.handler))
	defer srv.Close()

	path := filepath.Join(t.TempDir(), "oauth.json")
	s, err := New(path)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	s.SetClient("claude-code", &TokenClient{TokenURL: srv.URL, ClientID: ClaudeCodeClientID, HTTP: srv.Client()})

	// No connections yet: a clear error, not a panic.
	if _, err := s.AccessToken(context.Background(), "claude-code"); err == nil || !strings.Contains(err.Error(), "no claude-code connection") {
		t.Fatalf("AccessToken without connection = %v", err)
	}

	// A fresh token is returned as-is, no refresh call.
	if err := s.Add(Connection{
		Provider: "claude-code", Account: "a@example.com",
		AccessToken: "tok-1", RefreshToken: "ref-1",
		ExpiresAt: time.Now().Add(time.Hour),
	}); err != nil {
		t.Fatal(err)
	}
	tok, err := s.AccessToken(context.Background(), "claude-code")
	if err != nil || tok != "tok-1" || m.refreshes != 0 {
		t.Fatalf("AccessToken = %q, %v, refreshes = %d", tok, err, m.refreshes)
	}

	// An expiring token is refreshed and the new tokens are stored.
	if err := s.Add(Connection{
		Provider: "claude-code", Account: "a@example.com",
		AccessToken: "tok-1", RefreshToken: "ref-1",
		ExpiresAt: time.Now().Add(2 * time.Minute), // inside the 5m margin
	}); err != nil {
		t.Fatal(err)
	}
	tok, err = s.AccessToken(context.Background(), "claude-code")
	if err != nil || tok != "access-2" || m.refreshes != 1 {
		t.Fatalf("AccessToken after refresh = %q, %v, refreshes = %d", tok, err, m.refreshes)
	}
	if got := s.Connections("claude-code"); len(got) != 1 || got[0].RefreshToken != "refresh-2" || got[0].RefreshError != "" {
		t.Fatalf("stored after refresh = %+v", got)
	}

	// Two connections with round-robin: calls alternate.
	if err := s.Add(Connection{
		Provider: "claude-code", Account: "b@example.com",
		AccessToken: "tok-b", RefreshToken: "ref-b",
		ExpiresAt: time.Now().Add(time.Hour),
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.SetRoundRobin("claude-code", true); err != nil {
		t.Fatal(err)
	}
	// Connection a was just refreshed (access-2, still fresh); b is tok-b.
	tok1, _ := s.AccessToken(context.Background(), "claude-code")
	tok2, _ := s.AccessToken(context.Background(), "claude-code")
	if tok1 == tok2 {
		t.Fatalf("round-robin did not alternate: %q %q", tok1, tok2)
	}
}

func TestStoreCorruptFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "oauth.json")
	if err := os.WriteFile(path, []byte(`{oops`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := New(path); err == nil {
		t.Fatal("expected error for a corrupt store file")
	}
}

func TestMintMuseKey(t *testing.T) {
	var gotAuth, gotVersion, gotBody string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		gotVersion = r.Header.Get("x-api-version")
		raw, _ := io.ReadAll(r.Body)
		gotBody = string(raw)
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"api_key":"LLM|test-key-123"}`)
	}))
	defer srv.Close()
	key, err := MintMuseKey(context.Background(), srv.Client(), srv.URL, "identity-abc")
	if err != nil {
		t.Fatalf("MintMuseKey: %v", err)
	}
	if key != "LLM|test-key-123" {
		t.Fatalf("key = %q", key)
	}
	if gotAuth != "Bearer identity-abc" {
		t.Fatalf("Authorization = %q, want Bearer identity-abc", gotAuth)
	}
	if gotVersion != "1.0.0" {
		t.Fatalf("x-api-version = %q, want 1.0.0", gotVersion)
	}
	if gotBody != "{}" {
		t.Fatalf("body = %q, want {}", gotBody)
	}
}

func TestMintMuseKeyRejectedIdentityIsInvalidGrant(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		fmt.Fprint(w, `{"error":"unauthorized"}`)
	}))
	defer srv.Close()
	_, err := MintMuseKey(context.Background(), srv.Client(), srv.URL, "dead-identity")
	if err == nil || !IsInvalidGrant(err) {
		t.Fatalf("err = %v, want an invalid_grant error (sign in again, not a retry)", err)
	}
}

func TestRefreshMintsMuseKey(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer identity-xyz" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"api_key":"LLM|minted-2"}`)
	}))
	defer srv.Close()
	tc := &TokenClient{MintKeyURL: srv.URL, ClientID: MetaClientID, HTTP: srv.Client()}
	resp, err := tc.Refresh(context.Background(), "identity-xyz")
	if err != nil {
		t.Fatalf("Refresh (mint): %v", err)
	}
	if resp.AccessToken != "LLM|minted-2" {
		t.Fatalf("access token = %q, want the minted key", resp.AccessToken)
	}
	if resp.ExpiresIn != int(MuseMintedKeyLifetime/time.Second) {
		t.Fatalf("expires_in = %d, want %d (23h)", resp.ExpiresIn, int(MuseMintedKeyLifetime/time.Second))
	}
}

func TestOpenRouterAuthURLAndExchange(t *testing.T) {
	pkce := PKCE{Verifier: "dBjftJeZ4CVP-mB92K27uhbUJU1p1r_wW1gFWFOEjXk", Challenge: "E9Melhoa2OwvFrEMTJguCHaoeK1t8URWbuGJSstw-cM", State: "s"}
	u, err := url.Parse(OpenRouterAuthURL("http://localhost:8080/oauth/callback", pkce))
	if err != nil {
		t.Fatal(err)
	}
	q := u.Query()
	if u.Host != "openrouter.ai" || u.Path != "/auth" {
		t.Fatalf("auth URL = %q, want openrouter.ai/auth", u.String())
	}
	if q.Get("callback_url") != "http://localhost:8080/oauth/callback" || q.Get("code_challenge") != pkce.Challenge || q.Get("code_challenge_method") != "S256" {
		t.Fatalf("openrouter auth URL params = %v", q)
	}
	if q.Get("client_id") != "" || q.Get("state") != "" {
		t.Fatalf("openrouter auth URL must carry no client_id/state: %v", q)
	}

	var got map[string]string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Content-Type") != "application/json" {
			t.Errorf("Content-Type = %q, want application/json", r.Header.Get("Content-Type"))
		}
		_ = json.NewDecoder(r.Body).Decode(&got)
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"key":"sk-or-test-key"}`)
	}))
	defer srv.Close()
	key, err := ExchangeOpenRouterCode(context.Background(), srv.Client(), srv.URL, "auth-code-1", pkce.Verifier)
	if err != nil {
		t.Fatalf("ExchangeOpenRouterCode: %v", err)
	}
	if key != "sk-or-test-key" {
		t.Fatalf("key = %q", key)
	}
	if got["code"] != "auth-code-1" || got["code_verifier"] != pkce.Verifier || got["code_challenge_method"] != "S256" {
		t.Fatalf("exchange body = %v", got)
	}
}

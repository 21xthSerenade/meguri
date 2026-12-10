package accounts

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/21xthSerenade/meguri/internal/crypto"
	"github.com/21xthSerenade/meguri/internal/db"
	"github.com/21xthSerenade/meguri/internal/oauth"
)

// mockTokenServer answers refresh_token grants. mode controls the
// answer: "ok" rotates both tokens, "ok-same-refresh" keeps the old
// refresh token, "invalid-grant" rejects with 400 invalid_grant.
func mockTokenServer(t *testing.T, mode string, calls *atomic.Int32) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if err := r.ParseForm(); err != nil {
			t.Errorf("parse form: %v", err)
		}
		if r.Form.Get("grant_type") != "refresh_token" {
			t.Errorf("grant_type = %q, want refresh_token", r.Form.Get("grant_type"))
		}
		if r.Form.Get("refresh_token") != "refresh-456" {
			t.Errorf("refresh_token = %q, want refresh-456", r.Form.Get("refresh_token"))
		}
		w.Header().Set("Content-Type", "application/json")
		switch mode {
		case "ok":
			fmt.Fprint(w, `{"access_token":"new-access","refresh_token":"new-refresh","expires_in":3600,"token_type":"Bearer"}`)
		case "ok-same-refresh":
			fmt.Fprint(w, `{"access_token":"new-access-2","expires_in":1800,"token_type":"Bearer"}`)
		case "invalid-grant":
			w.WriteHeader(http.StatusBadRequest)
			fmt.Fprint(w, `{"error":"invalid_grant","error_description":"Token has been expired or revoked."}`)
		default:
			w.WriteHeader(http.StatusInternalServerError)
			fmt.Fprint(w, `{"error":"server_error"}`)
		}
	}))
}

func testOAuthService(t *testing.T) (*Service, *db.DB, context.Context) {
	t.Helper()
	ctx := context.Background()
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	key := make([]byte, crypto.DeviceKeySize)
	for i := range key {
		key[i] = byte(i)
	}
	svc, err := New(database, testRegistry(t), key)
	if err != nil {
		t.Fatal(err)
	}
	return svc, database, ctx
}

func TestOAuthAutoRefresh(t *testing.T) {
	svc, database, ctx := testOAuthService(t)
	var calls atomic.Int32
	server := mockTokenServer(t, "ok", &calls)
	defer server.Close()
	svc.SetRefresher(func(ctx context.Context, providerID string) (*oauth.TokenClient, error) {
		if providerID != "fake" {
			return nil, fmt.Errorf("no automatic refresh for provider %q", providerID)
		}
		return &oauth.TokenClient{TokenURL: server.URL, ClientID: "test-client"}, nil
	})

	// Expired access token + refresh token on file.
	if _, err := svc.AddOAuth(ctx, db.ProviderAccount{ID: "a2", ProviderID: "fake", Name: "OAuth"},
		"old-access", "refresh-456", time.Now().Add(-time.Hour)); err != nil {
		t.Fatalf("AddOAuth: %v", err)
	}
	got, err := svc.tokenFn("a2")(ctx)
	if err != nil {
		t.Fatalf("tokenFn on expired token: %v", err)
	}
	if got != "new-access" {
		t.Fatalf("tokenFn = %q, want new-access", got)
	}
	if calls.Load() != 1 {
		t.Fatalf("refresh calls = %d, want 1", calls.Load())
	}
	// The new tokens are persisted (rotated refresh token included).
	stored, err := database.GetOAuthToken(ctx, "a2")
	if err != nil {
		t.Fatal(err)
	}
	// Decrypt with the service key: rebuild it the same way.
	key := make([]byte, crypto.DeviceKeySize)
	for i := range key {
		key[i] = byte(i)
	}
	acc, err := crypto.Decrypt(key, stored.AccessTokenEncrypted)
	if err != nil || string(acc) != "new-access" {
		t.Fatalf("stored access token: %q err=%v", acc, err)
	}
	ref, err := crypto.Decrypt(key, stored.RefreshTokenEncrypted)
	if err != nil || string(ref) != "new-refresh" {
		t.Fatalf("stored refresh token: %q err=%v", ref, err)
	}
	if time.Until(stored.ExpiresAt) < 30*time.Minute {
		t.Fatalf("stored expiry too soon: %v", stored.ExpiresAt)
	}
	// Second call: token is fresh now, no second refresh.
	if got2, err := svc.tokenFn("a2")(ctx); err != nil || got2 != "new-access" {
		t.Fatalf("second tokenFn: %q %v", got2, err)
	}
	if calls.Load() != 1 {
		t.Fatalf("refresh calls after fresh token = %d, want 1", calls.Load())
	}
}

func TestOAuthRefreshKeepsOldRefreshToken(t *testing.T) {
	svc, database, ctx := testOAuthService(t)
	var calls atomic.Int32
	server := mockTokenServer(t, "ok-same-refresh", &calls)
	defer server.Close()
	svc.SetRefresher(func(ctx context.Context, providerID string) (*oauth.TokenClient, error) {
		return &oauth.TokenClient{TokenURL: server.URL, ClientID: "test-client"}, nil
	})
	if _, err := svc.AddOAuth(ctx, db.ProviderAccount{ID: "a2", ProviderID: "fake", Name: "OAuth"},
		"old-access", "refresh-456", time.Now().Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	if got, err := svc.tokenFn("a2")(ctx); err != nil || got != "new-access-2" {
		t.Fatalf("tokenFn = %q %v", got, err)
	}
	stored, err := database.GetOAuthToken(ctx, "a2")
	if err != nil {
		t.Fatal(err)
	}
	key := make([]byte, crypto.DeviceKeySize)
	for i := range key {
		key[i] = byte(i)
	}
	ref, err := crypto.Decrypt(key, stored.RefreshTokenEncrypted)
	if err != nil || string(ref) != "refresh-456" {
		t.Fatalf("refresh token should be kept when the provider does not rotate it: %q err=%v", ref, err)
	}
}

func TestOAuthRefreshFailuresAreHonest(t *testing.T) {
	// No refresher configured at all: expired token => re-login.
	svc, _, ctx := testOAuthService(t)
	if _, err := svc.AddOAuth(ctx, db.ProviderAccount{ID: "a2", ProviderID: "fake", Name: "OAuth"},
		"old-access", "refresh-456", time.Now().Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.tokenFn("a2")(ctx); !errors.Is(err, ErrReauthRequired) {
		t.Fatalf("no refresher: err=%v, want ErrReauthRequired", err)
	}

	// No refresh token on file: expired token => re-login.
	svc2, _, ctx2 := testOAuthService(t)
	svc2.SetRefresher(func(ctx context.Context, providerID string) (*oauth.TokenClient, error) {
		return &oauth.TokenClient{TokenURL: "http://example.invalid", ClientID: "x"}, nil
	})
	if _, err := svc2.AddOAuth(ctx2, db.ProviderAccount{ID: "b2", ProviderID: "fake", Name: "OAuth"},
		"old-access", "", time.Now().Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, err := svc2.tokenFn("b2")(ctx2); !errors.Is(err, ErrReauthRequired) {
		t.Fatalf("no refresh token: err=%v, want ErrReauthRequired", err)
	}

	// Provider rejects the refresh (revoked grant): re-login, and the
	// message must say so, not "upstream 400".
	svc3, _, ctx3 := testOAuthService(t)
	var calls atomic.Int32
	server := mockTokenServer(t, "invalid-grant", &calls)
	defer server.Close()
	svc3.SetRefresher(func(ctx context.Context, providerID string) (*oauth.TokenClient, error) {
		return &oauth.TokenClient{TokenURL: server.URL, ClientID: "test-client"}, nil
	})
	if _, err := svc3.AddOAuth(ctx3, db.ProviderAccount{ID: "c2", ProviderID: "fake", Name: "OAuth"},
		"old-access", "refresh-456", time.Now().Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	_, err := svc3.tokenFn("c2")(ctx3)
	if !errors.Is(err, ErrReauthRequired) {
		t.Fatalf("invalid grant: err=%v, want ErrReauthRequired", err)
	}
	if !strings.Contains(err.Error(), "revoked") {
		t.Fatalf("invalid grant message should mention revocation: %v", err)
	}

	// Unknown provider (no token endpoint): re-login with the reason.
	svc4, _, ctx4 := testOAuthService(t)
	svc4.SetRefresher(func(ctx context.Context, providerID string) (*oauth.TokenClient, error) {
		return nil, fmt.Errorf("no automatic refresh for provider %q", providerID)
	})
	if _, err := svc4.AddOAuth(ctx4, db.ProviderAccount{ID: "d2", ProviderID: "fake", Name: "OAuth"},
		"old-access", "refresh-456", time.Now().Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	_, err = svc4.tokenFn("d2")(ctx4)
	if !errors.Is(err, ErrReauthRequired) {
		t.Fatalf("unknown provider: err=%v, want ErrReauthRequired", err)
	}

	// A fresh (non-expired) token never touches the refresher.
	svc5, _, ctx5 := testOAuthService(t)
	var calls5 atomic.Int32
	svc5.SetRefresher(func(ctx context.Context, providerID string) (*oauth.TokenClient, error) {
		calls5.Add(1)
		return &oauth.TokenClient{TokenURL: "http://example.invalid", ClientID: "x"}, nil
	})
	if _, err := svc5.AddOAuth(ctx5, db.ProviderAccount{ID: "e2", ProviderID: "fake", Name: "OAuth"},
		"fresh-access", "refresh-456", time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if got, err := svc5.tokenFn("e2")(ctx5); err != nil || got != "fresh-access" {
		t.Fatalf("fresh tokenFn = %q %v", got, err)
	}
	if calls5.Load() != 0 {
		t.Fatalf("fresh token triggered %d refresh calls", calls5.Load())
	}
}

func TestOAuthRefreshConcurrentRefreshesOnce(t *testing.T) {
	svc, _, ctx := testOAuthService(t)
	var calls atomic.Int32
	server := mockTokenServer(t, "ok", &calls)
	defer server.Close()
	svc.SetRefresher(func(ctx context.Context, providerID string) (*oauth.TokenClient, error) {
		return &oauth.TokenClient{TokenURL: server.URL, ClientID: "test-client"}, nil
	})
	if _, err := svc.AddOAuth(ctx, db.ProviderAccount{ID: "a2", ProviderID: "fake", Name: "OAuth"},
		"old-access", "refresh-456", time.Now().Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 8)
	for i := 0; i < 8; i++ {
		go func() {
			_, err := svc.tokenFn("a2")(ctx)
			done <- err
		}()
	}
	for i := 0; i < 8; i++ {
		if err := <-done; err != nil {
			t.Fatalf("concurrent tokenFn: %v", err)
		}
	}
	if calls.Load() != 1 {
		t.Fatalf("concurrent refresh calls = %d, want 1", calls.Load())
	}
}

func TestOAuthClientConfigRoundTrip(t *testing.T) {
	svc, _, ctx := testOAuthService(t)
	// Nothing stored yet.
	cfg, err := svc.GetOAuthClientConfig(ctx, "gemini")
	if err != nil || cfg.Configured {
		t.Fatalf("unconfigured gemini: cfg=%+v err=%v", cfg, err)
	}
	if secret, err := svc.OAuthClientSecret(ctx, "gemini"); err != nil || secret != "" {
		t.Fatalf("unconfigured secret = %q err=%v", secret, err)
	}
	// Store id + secret, read the id back; the secret comes back
	// only through OAuthClientSecret, never through Get.
	if err := svc.SetOAuthClientConfig(ctx, "gemini", "google-client-1", "google-secret-1"); err != nil {
		t.Fatalf("SetOAuthClientConfig: %v", err)
	}
	cfg, err = svc.GetOAuthClientConfig(ctx, "gemini")
	if err != nil || !cfg.Configured || cfg.ClientID != "google-client-1" || cfg.ClientSecret != "" {
		t.Fatalf("GetOAuthClientConfig = %+v err=%v (secret must never be returned here)", cfg, err)
	}
	if secret, err := svc.OAuthClientSecret(ctx, "gemini"); err != nil || secret != "google-secret-1" {
		t.Fatalf("OAuthClientSecret = %q err=%v", secret, err)
	}
	// Saving without a secret clears the stored one.
	if err := svc.SetOAuthClientConfig(ctx, "gemini", "google-client-2", ""); err != nil {
		t.Fatalf("SetOAuthClientConfig (clear secret): %v", err)
	}
	if secret, err := svc.OAuthClientSecret(ctx, "gemini"); err != nil || secret != "" {
		t.Fatalf("secret after clear = %q err=%v", secret, err)
	}
	// Providers without a BYO client are rejected, and an empty id
	// is rejected too.
	if err := svc.SetOAuthClientConfig(ctx, "openai", "x", ""); err == nil {
		t.Fatal("openai accepted a BYO OAuth client, want rejection")
	}
	if err := svc.SetOAuthClientConfig(ctx, "gemini", "", ""); err == nil {
		t.Fatal("empty client id accepted, want rejection")
	}
}

func TestOAuthRefreshMintsMuseKey(t *testing.T) {
	svc, database, ctx := testOAuthService(t)
	var gotAuth string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		if r.Header.Get("x-api-version") != "1.0.0" {
			t.Errorf("x-api-version = %q, want 1.0.0", r.Header.Get("x-api-version"))
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"api_key":"LLM|minted-refresh"}`)
	}))
	defer server.Close()
	svc.SetRefresher(func(ctx context.Context, providerID string) (*oauth.TokenClient, error) {
		if providerID != "muse" {
			return nil, fmt.Errorf("no automatic refresh for provider %q", providerID)
		}
		return &oauth.TokenClient{MintKeyURL: server.URL, ClientID: oauth.MetaClientID}, nil
	})
	// Stored OAuth account: access = minted key (expired), refresh
	// = the Meta identity token. tokenFn must re-mint with the
	// identity token and persist the new key, keeping the identity.
	if _, err := svc.AddOAuth(ctx, db.ProviderAccount{ID: "m1", ProviderID: "muse", Name: "Muse AI (Meta Account)"},
		"LLM|old-key", "identity-789", time.Now().Add(-time.Hour)); err != nil {
		t.Fatalf("AddOAuth: %v", err)
	}
	got, err := svc.tokenFn("m1")(ctx)
	if err != nil {
		t.Fatalf("tokenFn on expired muse key: %v", err)
	}
	if got != "LLM|minted-refresh" {
		t.Fatalf("tokenFn = %q, want the re-minted key", got)
	}
	if gotAuth != "Bearer identity-789" {
		t.Fatalf("mint Authorization = %q, want Bearer identity-789", gotAuth)
	}
	stored, err := database.GetOAuthToken(ctx, "m1")
	if err != nil {
		t.Fatal(err)
	}
	key := make([]byte, crypto.DeviceKeySize)
	for i := range key {
		key[i] = byte(i)
	}
	acc, err := crypto.Decrypt(key, stored.AccessTokenEncrypted)
	if err != nil || string(acc) != "LLM|minted-refresh" {
		t.Fatalf("stored access token: %q err=%v", acc, err)
	}
	ref, err := crypto.Decrypt(key, stored.RefreshTokenEncrypted)
	if err != nil || string(ref) != "identity-789" {
		t.Fatalf("stored refresh (identity) token changed: %q err=%v", ref, err)
	}
	if time.Until(stored.ExpiresAt) < 22*time.Hour {
		t.Fatalf("stored expiry too soon: %v (minted keys live ~24h)", stored.ExpiresAt)
	}
}

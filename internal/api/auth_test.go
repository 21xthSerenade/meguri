package api

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// doAuthReq is doReq with extra headers (Cookie for the session).
func doAuthReq(t *testing.T, srv *Server, method, path, body string, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	var rd io.Reader
	if body != "" {
		rd = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, path, rd)
	req.RemoteAddr = "127.0.0.1:1"
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	return rec
}

func sessionCookie(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	for _, c := range rec.Result().Cookies() {
		if c.Name == "meguri_session" {
			if c.Value == "" {
				t.Fatal("empty session cookie")
			}
			return c.Name + "=" + c.Value
		}
	}
	t.Fatal("no meguri_session cookie in response")
	return ""
}

func decodeBody(t *testing.T, rec *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var body map[string]any
	if err := json.NewDecoder(rec.Body).Decode(&body); err != nil {
		t.Fatalf("decode body: %v (status %d, raw %q)", err, rec.Code, rec.Body.String())
	}
	return body
}

func registerTestUser(t *testing.T, srv *Server) (seed string, cookie string) {
	t.Helper()
	rec := doAuthReq(t, srv, "POST", "/api/v3/auth/register", `{"name":"Arief","email":"arief@example.com","password":"password123"}`, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("register status = %d: %s", rec.Code, rec.Body.String())
	}
	body := decodeBody(t, rec)
	seed, _ = body["seed_phrase"].(string)
	if len(strings.Fields(seed)) != 12 {
		t.Fatalf("register seed has %d words", len(strings.Fields(seed)))
	}
	return seed, sessionCookie(t, rec)
}

func TestAuthStatusAndGate(t *testing.T) {
	srv, _ := testServer(t)

	// No account yet: gate open, dashboard works without a session.
	rec := doAuthReq(t, srv, "GET", "/api/v3/auth/status", "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	if body := decodeBody(t, rec); body["has_user"] != false {
		t.Fatalf("status body: %v", body)
	}
	rec = doAuthReq(t, srv, "GET", "/api/v3/providers", "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("providers without account = %d, want 200 (gate open)", rec.Code)
	}

	// Register: gate closes for the dashboard API.
	_, cookie := registerTestUser(t, srv)
	rec = doAuthReq(t, srv, "GET", "/api/v3/auth/status", "", nil)
	if body := decodeBody(t, rec); body["has_user"] != true || body["logged_in"] != false {
		t.Fatalf("status after register, no cookie: %v", body)
	}
	rec = doAuthReq(t, srv, "GET", "/api/v3/providers", "", nil)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("providers without session = %d, want 401", rec.Code)
	}
	if body := decodeBody(t, rec); body["error"].(map[string]any)["code"] != "auth_required" {
		t.Fatalf("providers 401 body: %v", body)
	}
	rec = doAuthReq(t, srv, "GET", "/api/v3/providers", "", map[string]string{"Cookie": cookie})
	if rec.Code != http.StatusOK {
		t.Fatalf("providers with session = %d: %s", rec.Code, rec.Body.String())
	}
	// /v1 stays localhost-only, no session needed, even with an account.
	rec = doAuthReq(t, srv, "GET", "/v1/models", "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("v1/models without session = %d, want 200", rec.Code)
	}
	// Health stays public.
	rec = doAuthReq(t, srv, "GET", "/api/v3/health", "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("health = %d, want 200", rec.Code)
	}
}

func TestAuthLoginLogoutAndMe(t *testing.T) {
	srv, _ := testServer(t)
	seed, cookie := registerTestUser(t, srv)
	_ = seed

	rec := doAuthReq(t, srv, "GET", "/api/v3/auth/me", "", map[string]string{"Cookie": cookie})
	if rec.Code != http.StatusOK {
		t.Fatalf("me = %d: %s", rec.Code, rec.Body.String())
	}
	if body := decodeBody(t, rec); body["user"].(map[string]any)["email"] != "arief@example.com" {
		t.Fatalf("me body: %v", body)
	}

	// Wrong password: 401, same message as unknown email.
	rec = doAuthReq(t, srv, "POST", "/api/v3/auth/login", `{"email":"arief@example.com","password":"nope-nope-nope"}`, nil)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("wrong password login = %d, want 401", rec.Code)
	}
	// Right password: new session.
	rec = doAuthReq(t, srv, "POST", "/api/v3/auth/login", `{"email":"arief@example.com","password":"password123"}`, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("login = %d: %s", rec.Code, rec.Body.String())
	}
	cookie2 := sessionCookie(t, rec)
	if cookie2 == cookie {
		t.Fatal("login returned the same session token as register")
	}
	// Logout kills that session only.
	rec = doAuthReq(t, srv, "POST", "/api/v3/auth/logout", "", map[string]string{"Cookie": cookie2})
	if rec.Code != http.StatusOK {
		t.Fatalf("logout = %d", rec.Code)
	}
	rec = doAuthReq(t, srv, "GET", "/api/v3/providers", "", map[string]string{"Cookie": cookie2})
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("providers after logout = %d, want 401", rec.Code)
	}
	rec = doAuthReq(t, srv, "GET", "/api/v3/providers", "", map[string]string{"Cookie": cookie})
	if rec.Code != http.StatusOK {
		t.Fatalf("other session after logout = %d, want 200", rec.Code)
	}
	// Second account on the same device is refused.
	rec = doAuthReq(t, srv, "POST", "/api/v3/auth/register", `{"name":"B","email":"b@example.com","password":"password123"}`, nil)
	if rec.Code != http.StatusConflict {
		t.Fatalf("second register = %d, want 409", rec.Code)
	}
}

func TestAuthSeedAndRecovery(t *testing.T) {
	srv, _ := testServer(t)
	seed, cookie := registerTestUser(t, srv)

	// Seed is shown again only with the password.
	rec := doAuthReq(t, srv, "POST", "/api/v3/auth/seed", `{"password":"password123"}`, map[string]string{"Cookie": cookie})
	if rec.Code != http.StatusOK {
		t.Fatalf("seed show = %d: %s", rec.Code, rec.Body.String())
	}
	if body := decodeBody(t, rec); body["seed_phrase"] != seed {
		t.Fatalf("shown seed differs from register seed")
	}
	rec = doAuthReq(t, srv, "POST", "/api/v3/auth/seed", `{"password":"wrong-password"}`, map[string]string{"Cookie": cookie})
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("seed show with wrong password = %d, want 401", rec.Code)
	}

	// Regenerate: new phrase, old phrase no longer recovers.
	rec = doAuthReq(t, srv, "POST", "/api/v3/auth/seed/regenerate", `{"password":"password123"}`, map[string]string{"Cookie": cookie})
	if rec.Code != http.StatusOK {
		t.Fatalf("seed regenerate = %d: %s", rec.Code, rec.Body.String())
	}
	newSeed := decodeBody(t, rec)["seed_phrase"].(string)
	if newSeed == seed {
		t.Fatal("regenerated seed is identical")
	}
	rec = doAuthReq(t, srv, "POST", "/api/v3/auth/recover",
		`{"email":"arief@example.com","seed_phrase":"`+seed+`","new_password":"recovered789"}`, nil)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("recover with old seed = %d, want 401", rec.Code)
	}
	rec = doAuthReq(t, srv, "POST", "/api/v3/auth/recover",
		`{"email":"arief@example.com","seed_phrase":"`+newSeed+`","new_password":"recovered789"}`, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("recover with current seed = %d: %s", rec.Code, rec.Body.String())
	}
	// Old sessions are dead; new password works.
	rec = doAuthReq(t, srv, "GET", "/api/v3/providers", "", map[string]string{"Cookie": cookie})
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("session after recovery = %d, want 401", rec.Code)
	}
	rec = doAuthReq(t, srv, "POST", "/api/v3/auth/login", `{"email":"arief@example.com","password":"recovered789"}`, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("login after recovery = %d: %s", rec.Code, rec.Body.String())
	}
}

func TestAuthPairFlow(t *testing.T) {
	srv, _ := testServer(t)
	_, cookie := registerTestUser(t, srv)

	// Generate: manual, signed-in only.
	rec := doAuthReq(t, srv, "POST", "/api/v3/auth/pair/generate", "", map[string]string{"Cookie": cookie})
	if rec.Code != http.StatusOK {
		t.Fatalf("generate = %d: %s", rec.Code, rec.Body.String())
	}
	body := decodeBody(t, rec)
	code, _ := body["code"].(string)
	if len(code) != 6 {
		t.Fatalf("code = %q, want 6 digits", code)
	}
	if body["qr_url"] != "/api/v3/auth/pair/qr" {
		t.Fatalf("qr_url = %v", body["qr_url"])
	}
	// QR renders a real PNG.
	rec = doAuthReq(t, srv, "GET", "/api/v3/auth/pair/qr", "", map[string]string{"Cookie": cookie})
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "image/png" {
		t.Fatalf("qr = %d %q", rec.Code, rec.Header().Get("Content-Type"))
	}
	if !bytes.HasPrefix(rec.Body.Bytes(), []byte{0x89, 'P', 'N', 'G'}) {
		t.Fatal("qr body is not a PNG")
	}
	// Status shows the same code.
	rec = doAuthReq(t, srv, "GET", "/api/v3/auth/pair/status", "", map[string]string{"Cookie": cookie})
	if body := decodeBody(t, rec); body["code"] != code {
		t.Fatalf("status code = %v, want %q", body["code"], code)
	}
	// Generate is NOT available without a session (new device side).
	rec = doAuthReq(t, srv, "POST", "/api/v3/auth/pair/generate", "", nil)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("generate without session = %d, want 401", rec.Code)
	}

	// Wrong code burns the token: the old code is dead afterwards.
	rec = doAuthReq(t, srv, "POST", "/api/v3/auth/pair/redeem", `{"code":"000000"}`, nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("wrong code redeem = %d, want 400", rec.Code)
	}
	if body := decodeBody(t, rec); body["error"].(map[string]any)["code"] != "wrong_code" {
		t.Fatalf("wrong code body: %v", body)
	}
	rec = doAuthReq(t, srv, "POST", "/api/v3/auth/pair/redeem", `{"code":"`+code+`"}`, nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("old code after burn = %d, want 400", rec.Code)
	}
	// A fresh code was auto-generated: read it from status.
	rec = doAuthReq(t, srv, "GET", "/api/v3/auth/pair/status", "", map[string]string{"Cookie": cookie})
	fresh := decodeBody(t, rec)["code"].(string)
	if fresh == code || len(fresh) != 6 {
		t.Fatalf("fresh code after burn = %q (old %q)", fresh, code)
	}
	// Wrong email: rejected, token NOT burned.
	rec = doAuthReq(t, srv, "POST", "/api/v3/auth/pair/redeem", `{"code":"`+fresh+`","email":"someone-else@example.com"}`, nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("wrong email redeem = %d, want 400", rec.Code)
	}
	if body := decodeBody(t, rec); body["error"].(map[string]any)["code"] != "wrong_account" {
		t.Fatalf("wrong email body: %v", body)
	}
	// Correct code + matching email: works once, returns a snapshot.
	rec = doAuthReq(t, srv, "POST", "/api/v3/auth/pair/redeem", `{"code":"`+fresh+`","email":"arief@example.com"}`, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("redeem = %d: %s", rec.Code, rec.Body.String())
	}
	redeemBody := decodeBody(t, rec)
	if redeemBody["user"].(map[string]any)["email"] != "arief@example.com" {
		t.Fatalf("redeem user: %v", redeemBody["user"])
	}
	if redeemBody["snapshot"] == "" {
		t.Fatal("redeem returned no snapshot")
	}
	// Second use: no active token.
	rec = doAuthReq(t, srv, "POST", "/api/v3/auth/pair/redeem", `{"code":"`+fresh+`"}`, nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("second redeem = %d, want 404", rec.Code)
	}
}

func TestAuthBackupExportImport(t *testing.T) {
	srv, _ := testServer(t)
	_, cookie := registerTestUser(t, srv)

	// Export with the backup password; the file round-trips.
	rec := doAuthReq(t, srv, "POST", "/api/v3/auth/backup/export",
		`{"password":"backup-password","client":{"chats":[{"id":"c1","title":"hello"}],"lang":"id"}}`,
		map[string]string{"Cookie": cookie})
	if rec.Code != http.StatusOK {
		t.Fatalf("export = %d: %s", rec.Code, rec.Body.String())
	}
	fileBody := decodeBody(t, rec)
	fileJSON, err := json.Marshal(fileBody["file"])
	if err != nil {
		t.Fatal(err)
	}
	// Wrong password cannot import.
	rec = doAuthReq(t, srv, "POST", "/api/v3/auth/backup/import",
		`{"password":"wrong-password","file":`+string(fileJSON)+`}`,
		map[string]string{"Cookie": cookie})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("import with wrong password = %d, want 400", rec.Code)
	}
	// Import on the SAME device (same account): allowed, client comes back.
	rec = doAuthReq(t, srv, "POST", "/api/v3/auth/backup/import",
		`{"password":"backup-password","file":`+string(fileJSON)+`}`,
		map[string]string{"Cookie": cookie})
	if rec.Code != http.StatusOK {
		t.Fatalf("import = %d: %s", rec.Code, rec.Body.String())
	}
	imported := decodeBody(t, rec)["imported"].(map[string]any)
	if imported["accounts"] == nil {
		t.Fatalf("imported counts: %v", imported)
	}
	if client := imported["client"]; client == nil {
		t.Fatal("import did not return the client half (chats)")
	}

	// Import on a FRESH device (new server, no account, no session):
	// creates the account and signs it in.
	srv2, _ := testServer(t)
	rec = doAuthReq(t, srv2, "POST", "/api/v3/auth/backup/import",
		`{"password":"backup-password","file":`+string(fileJSON)+`}`, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("import on fresh device = %d: %s", rec.Code, rec.Body.String())
	}
	cookie2 := sessionCookie(t, rec)
	rec = doAuthReq(t, srv2, "GET", "/api/v3/auth/me", "", map[string]string{"Cookie": cookie2})
	if rec.Code != http.StatusOK {
		t.Fatalf("me on fresh device = %d: %s", rec.Code, rec.Body.String())
	}
	if body := decodeBody(t, rec); body["user"].(map[string]any)["email"] != "arief@example.com" {
		t.Fatalf("restored user: %v", body)
	}
	// The restored account logs in with the ORIGINAL password.
	rec = doAuthReq(t, srv2, "POST", "/api/v3/auth/login", `{"email":"arief@example.com","password":"password123"}`, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("login on restored device = %d: %s", rec.Code, rec.Body.String())
	}
	// ...but not with the backup password (that only opens the file).
	rec = doAuthReq(t, srv2, "POST", "/api/v3/auth/login", `{"email":"arief@example.com","password":"backup-password"}`, nil)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("login with backup password = %d, want 401", rec.Code)
	}
	// A foreign backup is rejected on a device that has an account.
	srv3, _ := testServer(t)
	_, cookie3 := registerTestUser(t, srv3) // different user id, same email? No: new device, new id.
	_ = cookie3
	rec = doAuthReq(t, srv3, "POST", "/api/v3/auth/backup/import",
		`{"password":"backup-password","file":`+string(fileJSON)+`}`,
		map[string]string{"Cookie": cookie3})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("foreign backup import = %d, want 400", rec.Code)
	}
}

func TestAuthEndpointsWithoutService(t *testing.T) {
	// A server built without SetAuth answers 503 on auth endpoints
	// and leaves the gate open (pre-auth behaviour).
	srv, _ := testServer(t)
	srv.Auth = nil
	rec := doAuthReq(t, srv, "GET", "/api/v3/auth/status", "", nil)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status without auth service = %d, want 503", rec.Code)
	}
	rec = doAuthReq(t, srv, "GET", "/api/v3/providers", "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("providers without auth service = %d, want 200", rec.Code)
	}
}

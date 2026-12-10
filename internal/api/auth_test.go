package api

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/21xthSerenade/meguri/internal/mdns"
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

func TestPairLANAndRedeemLocalhostGuard(t *testing.T) {
	srv, _ := testServer(t)
	_, cookie := registerTestUser(t, srv)

	// C27: the LAN endpoint reports addresses + the manual guide.
	rec := doAuthReq(t, srv, "GET", "/api/v3/auth/pair/lan", "", map[string]string{"Cookie": cookie})
	if rec.Code != http.StatusOK {
		t.Fatalf("pair/lan status = %d: %s", rec.Code, rec.Body.String())
	}
	body := decodeBody(t, rec)
	guide, _ := body["guide"].(string)
	if !strings.Contains(guide, "--allow-lan") || !strings.Contains(guide, "NOT localhost") {
		t.Fatalf("pair/lan guide = %q, want the --allow-lan + not-localhost instructions", guide)
	}
	if _, ok := body["lan_addresses"]; !ok {
		t.Fatal("pair/lan response has no lan_addresses")
	}

	// A redeem POST from a localhost browser page is the new device
	// talking to itself: rejected with a clear message, and the
	// (non-existent) token is never touched.
	rec = doAuthReq(t, srv, "POST", "/api/v3/auth/pair/redeem", `{"code":"123456"}`,
		map[string]string{"Origin": "http://localhost:8080"})
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "redeem_localhost") {
		t.Fatalf("localhost redeem = %d: %s, want 400 redeem_localhost", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "192.168") {
		t.Fatalf("localhost redeem body does not tell the user what to type instead: %s", rec.Body.String())
	}
	// The same request without an Origin header reaches the normal
	// path (no active token → 404), so curl/tests still work.
	rec = doAuthReq(t, srv, "POST", "/api/v3/auth/pair/redeem", `{"code":"123456"}`, nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("no-Origin redeem = %d, want 404: %s", rec.Code, rec.Body.String())
	}
}

func TestPairDiscoverUnwiredAndWired(t *testing.T) {
	srv, _ := testServer(t)
	_, cookie := registerTestUser(t, srv)
	h := map[string]string{"Cookie": cookie}

	// C27: no discovery service wired → GET answers 200 with
	// available:false and an honest reason (not a 503), and POST
	// does not attempt a scan.
	rec := doAuthReq(t, srv, "GET", "/api/v3/auth/pair/discover", "", h)
	if rec.Code != http.StatusOK {
		t.Fatalf("discover GET unwired = %d: %s", rec.Code, rec.Body.String())
	}
	body := decodeBody(t, rec)
	if body["available"] != false {
		t.Fatalf("discover unwired body = %v, want available:false", body)
	}
	if peers, _ := body["peers"].([]any); len(peers) != 0 {
		t.Fatalf("discover unwired peers = %v, want empty", peers)
	}
	rec = doAuthReq(t, srv, "POST", "/api/v3/auth/pair/discover", `{"timeout_seconds":1}`, h)
	if rec.Code != http.StatusOK || decodeBody(t, rec)["available"] != false {
		t.Fatalf("discover POST unwired = %d: %s, want 200 available:false", rec.Code, rec.Body.String())
	}

	// Wired: GET returns the cached snapshot (nothing advertised,
	// nothing found yet) and POST runs a real 1s scan — on this VM
	// multicast sends are blocked, so the scan hears nothing, but
	// it must still answer 200 with scanned:true instead of failing.
	srv.SetDiscovery(mdns.New())
	rec = doAuthReq(t, srv, "GET", "/api/v3/auth/pair/discover", "", h)
	if rec.Code != http.StatusOK {
		t.Fatalf("discover GET wired = %d: %s", rec.Code, rec.Body.String())
	}
	body = decodeBody(t, rec)
	if body["advertising"] != false {
		t.Fatalf("discover wired body = %v, want advertising:false", body)
	}
	rec = doAuthReq(t, srv, "POST", "/api/v3/auth/pair/discover", `{"timeout_seconds":1}`, h)
	if rec.Code != http.StatusOK {
		t.Fatalf("discover POST wired = %d: %s", rec.Code, rec.Body.String())
	}
	body = decodeBody(t, rec)
	if body["scanned"] != true {
		t.Fatalf("discover POST body = %v, want scanned:true", body)
	}
	if sec, _ := body["scan_seconds"].(float64); sec != 1 {
		t.Fatalf("discover POST scan_seconds = %v, want 1", body["scan_seconds"])
	}

	// pair/lan carries the same snapshot under "discovery".
	rec = doAuthReq(t, srv, "GET", "/api/v3/auth/pair/lan", "", h)
	if rec.Code != http.StatusOK {
		t.Fatalf("pair/lan = %d: %s", rec.Code, rec.Body.String())
	}
	disc, _ := decodeBody(t, rec)["discovery"].(map[string]any)
	if disc == nil {
		t.Fatal("pair/lan has no discovery object")
	}
	if _, ok := disc["peers"]; !ok {
		t.Fatalf("pair/lan discovery = %v, want a peers field", disc)
	}
}

func TestPairDiscoverMethodNotAllowed(t *testing.T) {
	srv, _ := testServer(t)
	_, cookie := registerTestUser(t, srv)
	rec := doAuthReq(t, srv, "PUT", "/api/v3/auth/pair/discover", "", map[string]string{"Cookie": cookie})
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("discover PUT = %d, want 405", rec.Code)
	}
}

func TestAuthSyncStatus(t *testing.T) {
	srv, _ := testServer(t)
	_, cookie := registerTestUser(t, srv)
	rec := doAuthReq(t, srv, "GET", "/api/v3/auth/sync/status", "", map[string]string{"Cookie": cookie})
	if rec.Code != http.StatusOK {
		t.Fatalf("sync/status = %d: %s", rec.Code, rec.Body.String())
	}
	body := decodeBody(t, rec)
	if note, _ := body["note"].(string); !strings.Contains(note, "incremental") {
		t.Fatalf("sync status note = %q, want the honest incremental-sync note", note)
	}
	if body["auto_backup_ready"] != false {
		t.Fatalf("sync status = %v, want auto_backup_ready=false before any export", body)
	}
	// Backup-now with no remembered key reports backed_up=false, not an error.
	rec = doAuthReq(t, srv, "POST", "/api/v3/auth/sync/backup-now", "", map[string]string{"Cookie": cookie})
	if rec.Code != http.StatusOK {
		t.Fatalf("sync/backup-now = %d: %s", rec.Code, rec.Body.String())
	}
	if body := decodeBody(t, rec); body["backed_up"] != false {
		t.Fatalf("backup-now body = %v, want backed_up=false", body)
	}
}

func TestAuthEmailSettingsEndpoints(t *testing.T) {
	srv, _ := testServer(t)
	_, cookie := registerTestUser(t, srv)
	h := map[string]string{"Cookie": cookie}

	// Nothing configured yet.
	rec := doAuthReq(t, srv, "GET", "/api/v3/auth/email/settings", "", h)
	if rec.Code != http.StatusOK {
		t.Fatalf("email settings GET = %d", rec.Code)
	}
	if body := decodeBody(t, rec); body["configured"] != false {
		t.Fatalf("email settings body = %v, want configured=false", body)
	}
	// Test send with nothing configured is a clear 400.
	rec = doAuthReq(t, srv, "POST", "/api/v3/auth/email/test", `{"to":"to@example.com"}`, h)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "no email provider") {
		t.Fatalf("email test with no config = %d: %s", rec.Code, rec.Body.String())
	}
	// Bad provider rejected.
	rec = doAuthReq(t, srv, "POST", "/api/v3/auth/email/settings",
		`{"provider":"pigeon","from":"me@example.com","secret":"x"}`, h)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("bad provider settings = %d, want 400", rec.Code)
	}
	// Save an SMTP config: stored, and the secret never comes back.
	rec = doAuthReq(t, srv, "POST", "/api/v3/auth/email/settings",
		`{"provider":"smtp","host":"127.0.0.1","port":1,"username":"u","from":"me@example.com","secret":"s3cret-password"}`, h)
	if rec.Code != http.StatusOK {
		t.Fatalf("save SMTP settings = %d: %s", rec.Code, rec.Body.String())
	}
	rec = doAuthReq(t, srv, "GET", "/api/v3/auth/email/settings", "", h)
	body := decodeBody(t, rec)
	if body["configured"] != true {
		t.Fatalf("email settings body = %v, want configured=true", body)
	}
	settings := body["settings"].(map[string]any)
	if settings["has_secret"] != true {
		t.Fatalf("email settings = %v, want has_secret=true", settings)
	}
	if _, hasSecret := settings["secret"]; hasSecret {
		t.Fatal("email settings response leaks the secret field")
	}
	// Test send fails (port 1 refuses) without leaking the secret.
	rec = doAuthReq(t, srv, "POST", "/api/v3/auth/email/test", `{"to":"to@example.com"}`, h)
	if rec.Code != http.StatusBadRequest || strings.Contains(rec.Body.String(), "s3cret") {
		t.Fatalf("SMTP test send = %d: %s", rec.Code, rec.Body.String())
	}
}

func TestAuthBackupsReencryptEndpoint(t *testing.T) {
	srv, _ := testServer(t)
	_, cookie := registerTestUser(t, srv)
	h := map[string]string{"Cookie": cookie}

	// No local backup files on a memory DB: re-encrypt is a no-op success.
	rec := doAuthReq(t, srv, "POST", "/api/v3/auth/backups/reencrypt",
		`{"old_password":"password123","new_password":"password123"}`, h)
	if rec.Code != http.StatusOK {
		t.Fatalf("reencrypt = %d: %s", rec.Code, rec.Body.String())
	}
	if body := decodeBody(t, rec); body["files"] != float64(0) || body["reencrypted"] != float64(0) {
		t.Fatalf("reencrypt body = %v, want files=0 reencrypted=0", body)
	}
	// New password must be the current login password.
	rec = doAuthReq(t, srv, "POST", "/api/v3/auth/backups/reencrypt",
		`{"old_password":"password123","new_password":"something-else"}`, h)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("reencrypt with non-login new password = %d, want 401", rec.Code)
	}
	// The backup list is empty on a memory DB, not an error.
	rec = doAuthReq(t, srv, "GET", "/api/v3/auth/backups", "", h)
	if rec.Code != http.StatusOK {
		t.Fatalf("backups list = %d: %s", rec.Code, rec.Body.String())
	}
	if body := decodeBody(t, rec); len(body["backups"].([]any)) != 0 {
		t.Fatalf("backups body = %v, want an empty list", body)
	}
}

package api

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// httpJSON posts/gets JSON against a live httptest server and returns
// the status, the decoded body, and any session cookie set.
func httpJSON(t *testing.T, method, url, body, cookie string) (int, map[string]any, string) {
	t.Helper()
	var rd io.Reader
	if body != "" {
		rd = strings.NewReader(body)
	}
	req, err := http.NewRequest(method, url, rd)
	if err != nil {
		t.Fatalf("new request %s %s: %v", method, url, err)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if cookie != "" {
		req.Header.Set("Cookie", cookie)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("do %s %s: %v", method, url, err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	var decoded map[string]any
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &decoded); err != nil {
			t.Fatalf("%s %s: decode %q: %v", method, url, raw, err)
		}
	}
	setCookie := ""
	for _, c := range resp.Cookies() {
		if c.Name == "meguri_session" {
			setCookie = c.Name + "=" + c.Value
		}
	}
	return resp.StatusCode, decoded, setCookie
}

func TestIncrementalSyncTwoServers(t *testing.T) {
	srvA, _ := testServer(t)
	srvB, _ := testServer(t)
	httpA := httptest.NewServer(srvA.Handler())
	defer httpA.Close()
	httpB := httptest.NewServer(srvB.Handler())
	defer httpB.Close()

	// 1. Register on A (the old device) and generate a pair code.
	status, _, cookieA := httpJSON(t, "POST", httpA.URL+"/api/v3/auth/register",
		`{"name":"Arief","email":"arief@example.com","password":"password123"}`, "")
	if status != http.StatusCreated {
		t.Fatalf("register on A = %d", status)
	}
	status, body, _ := httpJSON(t, "POST", httpA.URL+"/api/v3/auth/pair/generate", `{}`, cookieA)
	if status != http.StatusOK {
		t.Fatalf("pair/generate = %d: %v", status, body)
	}
	code, _ := body["code"].(string)
	if len(code) != 6 {
		t.Fatalf("pair code = %q, want 6 digits", code)
	}

	// 2. Redeem on A (as the new device's browser would, cross-origin)
	// and import the snapshot on B, passing the peer origin so B
	// stores the sync credential for later pull/push cycles.
	status, body, _ = httpJSON(t, "POST", httpA.URL+"/api/v3/auth/pair/redeem",
		`{"code":"`+code+`","email":""}`, "")
	if status != http.StatusOK {
		t.Fatalf("pair/redeem = %d: %v", status, body)
	}
	snapshot, _ := body["snapshot"].(string)
	if snapshot == "" {
		t.Fatal("redeem returned no snapshot")
	}
	sum := sha256.Sum256([]byte("meguri-pair-v1:" + code))
	keyB64 := base64.StdEncoding.EncodeToString(sum[:])
	importBody, _ := json.Marshal(map[string]any{
		"snapshot": snapshot, "key": keyB64, "peer_origin": httpA.URL,
	})
	status, body, cookieB := httpJSON(t, "POST", httpB.URL+"/api/v3/auth/backup/import",
		string(importBody), "")
	if status != http.StatusOK {
		t.Fatalf("backup/import on B = %d: %v", status, body)
	}
	if body["sync_peer_stored"] != true {
		t.Fatalf("import body = %v, want sync_peer_stored=true", body)
	}
	if cookieB == "" {
		t.Fatal("import on B set no session cookie")
	}

	// 3. A chat + message on A, then Sync Now on B: B pulls the delta.
	status, body, _ = httpJSON(t, "POST", httpA.URL+"/api/v3/chats",
		`{"title":"Rencana Jepang"}`, cookieA)
	if status != http.StatusCreated {
		t.Fatalf("create chat on A = %d: %v", status, body)
	}
	chatID, _ := body["id"].(string)
	status, _, _ = httpJSON(t, "POST", httpA.URL+"/api/v3/chats/"+chatID+"/messages",
		`{"role":"user","content":"halo"}`, cookieA)
	if status != http.StatusCreated {
		t.Fatalf("create message on A = %d", status)
	}
	status, body, _ = httpJSON(t, "POST", httpB.URL+"/api/v3/auth/sync/now", `{}`, cookieB)
	if status != http.StatusOK {
		t.Fatalf("sync/now on B = %d: %v", status, body)
	}
	peers, _ := body["sync"].(map[string]any)["peers"].([]any)
	if len(peers) != 1 {
		t.Fatalf("sync report peers = %v, want 1", body["sync"])
	}
	peer0 := peers[0].(map[string]any)
	if peer0["error"] != nil && peer0["error"] != "" {
		t.Fatalf("sync peer error = %v", peer0["error"])
	}
	pulled := peer0["pulled"].(map[string]any)
	if pulled["chats"] != float64(1) || pulled["messages"] != float64(1) {
		t.Fatalf("pulled = %v, want chats=1 messages=1", pulled)
	}
	// B now lists the chat.
	status, body, _ = httpJSON(t, "GET", httpB.URL+"/api/v3/chats", "", cookieB)
	if status != http.StatusOK {
		t.Fatalf("list chats on B = %d: %v", status, body)
	}
	found := false
	for _, c := range body["chats"].([]any) {
		if c.(map[string]any)["title"] == "Rencana Jepang" {
			found = true
		}
	}
	if !found {
		t.Fatalf("B chats = %v, want Rencana Jepang", body["chats"])
	}

	// 4. A second sync with nothing new applies nothing (incremental,
	// not a full re-send): the pulled counts are zero.
	status, body, _ = httpJSON(t, "POST", httpB.URL+"/api/v3/auth/sync/now", `{}`, cookieB)
	if status != http.StatusOK {
		t.Fatalf("second sync/now on B = %d: %v", status, body)
	}
	peers, _ = body["sync"].(map[string]any)["peers"].([]any)
	pulled = peers[0].(map[string]any)["pulled"].(map[string]any)
	if pulled["chats"] != float64(0) || pulled["messages"] != float64(0) {
		t.Fatalf("second sync pulled = %v, want chats=0 messages=0", pulled)
	}

	// 5. A chat on B, then Sync Now on B: the push carries it to A.
	status, body, _ = httpJSON(t, "POST", httpB.URL+"/api/v3/chats",
		`{"title":"Belanja Tokyo"}`, cookieB)
	if status != http.StatusCreated {
		t.Fatalf("create chat on B = %d: %v", status, body)
	}
	status, body, _ = httpJSON(t, "POST", httpB.URL+"/api/v3/auth/sync/now", `{}`, cookieB)
	if status != http.StatusOK {
		t.Fatalf("third sync/now on B = %d: %v", status, body)
	}
	peers, _ = body["sync"].(map[string]any)["peers"].([]any)
	pushed := peers[0].(map[string]any)["pushed"].(map[string]any)
	if pushed["chats"] != float64(1) {
		t.Fatalf("pushed = %v, want chats=1", pushed)
	}
	status, body, _ = httpJSON(t, "GET", httpA.URL+"/api/v3/chats", "", cookieA)
	if status != http.StatusOK {
		t.Fatalf("list chats on A = %d: %v", status, body)
	}
	found = false
	for _, c := range body["chats"].([]any) {
		if c.(map[string]any)["title"] == "Belanja Tokyo" {
			found = true
		}
	}
	if !found {
		t.Fatalf("A chats = %v, want Belanja Tokyo (pushed from B)", body["chats"])
	}

	// 6. Sync status on B reports incremental sync with the peer.
	status, body, _ = httpJSON(t, "GET", httpB.URL+"/api/v3/auth/sync/status", "", cookieB)
	if status != http.StatusOK {
		t.Fatalf("sync/status on B = %d: %v", status, body)
	}
	if body["incremental"] != true {
		t.Fatalf("sync status = %v, want incremental=true", body)
	}

	// 7. A wrong sync credential is rejected on the peer endpoint.
	req, _ := http.NewRequest("GET", httpA.URL+"/api/v3/auth/sync/delta", nil)
	req.Header.Set("X-Meguri-Sync-Token", "deadbeef:00")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("delta with bad credential: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("delta with bad credential = %d, want 401", resp.StatusCode)
	}

	// 8. Revoke the credential on A: the next sync from B fails and
	// records the error on the peer instead of crashing the cycle.
	status, body, _ = httpJSON(t, "GET", httpA.URL+"/api/v3/auth/sync/peers", "", cookieA)
	if status != http.StatusOK {
		t.Fatalf("sync/peers on A = %d: %v", status, body)
	}
	issued, _ := body["issued"].([]any)
	if len(issued) != 1 {
		t.Fatalf("issued on A = %v, want 1 credential", body["issued"])
	}
	credID, _ := issued[0].(map[string]any)["id"].(string)
	status, body, _ = httpJSON(t, "POST", httpA.URL+"/api/v3/auth/sync/peers/"+credID+"/revoke", `{}`, cookieA)
	if status != http.StatusOK {
		t.Fatalf("revoke = %d: %v", status, body)
	}
	status, body, _ = httpJSON(t, "POST", httpB.URL+"/api/v3/auth/sync/now", `{}`, cookieB)
	if status != http.StatusOK {
		t.Fatalf("sync/now after revoke = %d: %v", status, body)
	}
	peers, _ = body["sync"].(map[string]any)["peers"].([]any)
	if errStr, _ := peers[0].(map[string]any)["error"].(string); !strings.Contains(errStr, "revoked") {
		t.Fatalf("sync after revoke error = %q, want it to mention revoked", errStr)
	}

	// 9. Forgetting the peer stops future cycles (empty peer list).
	status, body, _ = httpJSON(t, "POST", httpB.URL+"/api/v3/auth/sync/peer/forget",
		`{"credential_id":"`+credID+`"}`, cookieB)
	if status != http.StatusOK {
		t.Fatalf("forget peer = %d: %v", status, body)
	}
	status, body, _ = httpJSON(t, "POST", httpB.URL+"/api/v3/auth/sync/now", `{}`, cookieB)
	if status != http.StatusOK {
		t.Fatalf("sync/now after forget = %d: %v", status, body)
	}
	peers, _ = body["sync"].(map[string]any)["peers"].([]any)
	if len(peers) != 0 {
		t.Fatalf("sync after forget peers = %v, want none", peers)
	}
}

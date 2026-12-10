package api

import (
	"strings"
	"testing"

	"github.com/21xthSerenade/meguri/internal/mitm"
)

func TestMITMEndpoints(t *testing.T) {
	srv, _ := testServer(t)
	svc := mitm.NewService(t.TempDir(), mitm.DefaultConfig())
	srv.SetMITM(svc)

	// Default: available, OFF, unacknowledged, not listening.
	rec := doReq(t, srv, "127.0.0.1:1", "GET", "/api/v3/mitm", "")
	if rec.Code != 200 {
		t.Fatalf("GET mitm = %d: %s", rec.Code, rec.Body.String())
	}
	body := decodeBody(t, rec)
	if body["available"] != true || body["enabled"] != false || body["listening"] != false {
		t.Fatalf("mitm default wrong: %v", body)
	}
	if body["warning"] == nil || body["warning"] == "" {
		t.Fatal("mitm status must carry the Risk Notice warning")
	}

	// Enabling without acknowledgement is refused.
	rec = doReq(t, srv, "127.0.0.1:1", "POST", "/api/v3/mitm", `{"enabled":true}`)
	if rec.Code != 400 {
		t.Fatalf("enable without ack should be 400, got %d: %s", rec.Code, rec.Body.String())
	}
	if svc.Listening() {
		t.Fatal("bridge must not listen after refused enable")
	}

	// Acknowledged enable starts the bridge.
	rec = doReq(t, srv, "127.0.0.1:1", "POST", "/api/v3/mitm", `{"enabled":true,"acknowledged":true}`)
	if rec.Code != 200 {
		t.Fatalf("acknowledged enable = %d: %s", rec.Code, rec.Body.String())
	}
	body = decodeBody(t, rec)
	if body["enabled"] != true || body["listening"] != true {
		t.Fatalf("bridge should be listening after enable: %v", body)
	}
	if body["ca_fingerprint"] == nil || body["ca_fingerprint"] == "" {
		t.Fatal("CA fingerprint should be reported after enable")
	}

	// The public CA certificate downloads as PEM; the key never does.
	rec = doReq(t, srv, "127.0.0.1:1", "GET", "/api/v3/mitm/ca", "")
	if rec.Code != 200 {
		t.Fatalf("GET mitm/ca = %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "BEGIN CERTIFICATE") {
		t.Fatalf("CA download is not a PEM certificate: %q", rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "PRIVATE KEY") {
		t.Fatal("CA download must never contain a private key")
	}

	// Disabling stops the listener cleanly.
	rec = doReq(t, srv, "127.0.0.1:1", "POST", "/api/v3/mitm", `{"enabled":false}`)
	if rec.Code != 200 {
		t.Fatalf("disable = %d: %s", rec.Code, rec.Body.String())
	}
	if body := decodeBody(t, rec); body["listening"] != false {
		t.Fatalf("bridge should be stopped after disable: %v", body)
	}
	if svc.Listening() {
		t.Fatal("bridge still listening after disable")
	}
}

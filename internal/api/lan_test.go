package api

import (
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/21xthSerenade/meguri/internal/observability"
)

// TestRemoteAllowed pins the Gap 3 rule: loopback always, private-LAN
// only with --allow-lan, public never.
func TestRemoteAllowed(t *testing.T) {
	cases := []struct {
		ip       string
		allowLAN bool
		want     bool
	}{
		{"127.0.0.1", false, true},
		{"127.0.0.1", true, true},
		{"::1", false, true},
		{"192.168.1.10", false, false},
		{"192.168.1.10", true, true},
		{"10.0.0.5", true, true},
		{"172.16.0.9", true, true},
		{"169.254.1.2", true, true},
		{"8.8.8.8", true, false},
		{"8.8.8.8", false, false},
		{"203.0.113.1", true, false},
	}
	for _, tc := range cases {
		if got := remoteAllowed(net.ParseIP(tc.ip), tc.allowLAN); got != tc.want {
			t.Errorf("remoteAllowed(%s, %v) = %v, want %v", tc.ip, tc.allowLAN, got, tc.want)
		}
	}
	if remoteAllowed(nil, true) {
		t.Error("remoteAllowed(nil) must be false")
	}
}

// TestLocalhostOnlyMiddlewareLAN proves the middleware itself follows
// the flag: a private-LAN remote gets 403 by default and 200 with
// AllowLAN set (httptest lets us fake the remote address).
func TestLocalhostOnlyMiddlewareLAN(t *testing.T) {
	logger := observability.NewLogger(io.Discard, observability.LevelError)
	ok := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) })
	for _, tc := range []struct {
		allowLAN bool
		want     int
	}{
		{false, http.StatusForbidden},
		{true, http.StatusOK},
	} {
		s := &Server{Logger: logger, AllowLAN: tc.allowLAN}
		req := httptest.NewRequest(http.MethodGet, "/api/v3/health", nil)
		req.RemoteAddr = "192.168.1.50:12345"
		rec := httptest.NewRecorder()
		s.localhostOnly(ok, logger).ServeHTTP(rec, req)
		if rec.Code != tc.want {
			t.Errorf("AllowLAN=%v: status %d, want %d", tc.allowLAN, rec.Code, tc.want)
		}
	}
	// Public remotes stay 403 even with AllowLAN.
	s := &Server{Logger: logger, AllowLAN: true}
	req := httptest.NewRequest(http.MethodGet, "/api/v3/health", nil)
	req.RemoteAddr = "8.8.8.8:12345"
	rec := httptest.NewRecorder()
	s.localhostOnly(ok, logger).ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Errorf("public remote with AllowLAN: status %d, want 403", rec.Code)
	}
}

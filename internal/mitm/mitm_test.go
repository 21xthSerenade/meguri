package mitm

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/21xthSerenade/meguri/internal/db"
)

func TestCAAndLeafVerify(t *testing.T) {
	dir := t.TempDir()
	ca, err := LoadOrCreateCA(dir)
	if err != nil {
		t.Fatalf("LoadOrCreateCA: %v", err)
	}
	if ca.Fingerprint == "" || !strings.Contains(ca.Fingerprint, ":") {
		t.Fatalf("bad fingerprint: %q", ca.Fingerprint)
	}
	// Loading again must reuse the same CA, not regenerate it.
	ca2, err := LoadOrCreateCA(dir)
	if err != nil {
		t.Fatalf("LoadOrCreateCA again: %v", err)
	}
	if ca2.Fingerprint != ca.Fingerprint {
		t.Fatalf("CA changed across loads: %s vs %s", ca.Fingerprint, ca2.Fingerprint)
	}
	// The key file must be private (0600).
	if st, err := os.Stat(filepath.Join(dir, "ca-key.pem")); err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("CA key file mode: %v, err %v", st, err)
	}
	leaf, err := ca.Leaf("example.com")
	if err != nil {
		t.Fatalf("Leaf: %v", err)
	}
	if leaf.Leaf == nil || len(leaf.Leaf.DNSNames) != 1 || leaf.Leaf.DNSNames[0] != "example.com" {
		t.Fatalf("bad leaf: %+v", leaf.Leaf)
	}
	roots := x509.NewCertPool()
	roots.AddCert(ca.Cert)
	if _, err := leaf.Leaf.Verify(x509.VerifyOptions{Roots: roots, DNSName: "example.com"}); err != nil {
		t.Fatalf("leaf does not verify against its CA: %v", err)
	}
}

func TestConfigValidate(t *testing.T) {
	if err := DefaultConfig().Validate(); err != nil {
		t.Errorf("default config should validate: %v", err)
	}
	// Enabling without acknowledgement is refused.
	if err := (Config{Enabled: true, Acknowledged: false, Listen: DefaultListen}).Validate(); err == nil {
		t.Error("enable without acknowledgement should fail")
	}
	// Non-loopback listen is refused.
	if err := (Config{Enabled: false, Listen: "0.0.0.0:18081"}).Validate(); err == nil {
		t.Error("non-loopback listen should fail")
	}
	if err := (Config{Enabled: true, Acknowledged: true, Listen: DefaultListen}).Validate(); err != nil {
		t.Errorf("enabled+acknowledged should validate: %v", err)
	}
}

func TestConfigLoadSave(t *testing.T) {
	d, err := db.OpenMemory()
	if err != nil {
		t.Fatalf("OpenMemory: %v", err)
	}
	defer d.Close()
	ctx := context.Background()
	if got := Load(ctx, d); got.Enabled {
		t.Fatalf("default must be off, got %+v", got)
	}
	cfg := Config{Enabled: true, Acknowledged: true, Listen: "127.0.0.1:18082"}
	if err := Save(ctx, d, cfg); err != nil {
		t.Fatalf("Save: %v", err)
	}
	if got := Load(ctx, d); got != cfg {
		t.Fatalf("load/save roundtrip: %+v != %+v", got, cfg)
	}
	// Saving "enabled without acknowledgement" must fail and must
	// not clobber the stored config.
	if err := Save(ctx, d, Config{Enabled: true, Listen: DefaultListen}); err == nil {
		t.Error("save without acknowledgement should fail")
	}
	if got := Load(ctx, d); got != cfg {
		t.Fatalf("failed save clobbered config: %+v", got)
	}
}

func TestBridgePlainForward(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("upstream-ok"))
	}))
	defer upstream.Close()
	svc := NewService(t.TempDir(), Config{Enabled: true, Acknowledged: true, Listen: "127.0.0.1:0"})
	if err := svc.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer svc.Stop()
	if !svc.Listening() {
		t.Fatal("bridge should be listening after Start")
	}
	proxyURL, _ := url.Parse("http://" + svc.Addr())
	client := &http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(proxyURL)}}
	resp, err := client.Get(upstream.URL + "/hello")
	if err != nil {
		t.Fatalf("GET through bridge: %v", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if string(body) != "upstream-ok" {
		t.Fatalf("unexpected body: %q", body)
	}
	if svc.Intercepted() != 1 {
		t.Fatalf("intercepted = %d, want 1", svc.Intercepted())
	}
	if svc.LastHost() == "" {
		t.Fatal("last host should be recorded")
	}
	// Stop is clean and the bridge reports stopped.
	if err := svc.Stop(); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if svc.Listening() {
		t.Fatal("bridge should be stopped after Stop")
	}
}

func TestBridgeCONNECTTLS(t *testing.T) {
	upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("tls-upstream-ok"))
	}))
	defer upstream.Close()
	svc := NewService(t.TempDir(), Config{Enabled: true, Acknowledged: true, Listen: "127.0.0.1:0"})
	// Trust the test upstream's certificate for the bridge's
	// upstream leg (production uses system roots).
	roots := x509.NewCertPool()
	roots.AddCert(upstream.Certificate())
	svc.UpstreamRoots = roots
	if err := svc.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer svc.Stop()
	caPEM, ok := svc.CACertPEM()
	if !ok {
		t.Fatal("CA cert should exist after Start")
	}
	caPool := x509.NewCertPool()
	if !caPool.AppendCertsFromPEM(caPEM) {
		t.Fatal("CA PEM did not parse")
	}
	proxyURL, _ := url.Parse("http://" + svc.Addr())
	client := &http.Client{Transport: &http.Transport{
		Proxy:           http.ProxyURL(proxyURL),
		TLSClientConfig: &tls.Config{RootCAs: caPool, MinVersion: tls.VersionTLS12},
	}}
	resp, err := client.Get(upstream.URL + "/hello")
	if err != nil {
		t.Fatalf("GET https through bridge: %v", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if string(body) != "tls-upstream-ok" {
		t.Fatalf("unexpected body: %q", body)
	}
	if svc.Intercepted() != 1 {
		t.Fatalf("intercepted = %d, want 1", svc.Intercepted())
	}
}

func TestStartRequiresAcknowledgement(t *testing.T) {
	svc := NewService(t.TempDir(), Config{Enabled: true, Acknowledged: false, Listen: "127.0.0.1:0"})
	if err := svc.Start(); err == nil {
		t.Fatal("Start without acknowledgement should fail")
		svc.Stop()
	}
	if svc.Listening() {
		t.Fatal("bridge must not listen after refused Start")
	}
	svc2 := NewService(t.TempDir(), Config{Enabled: false, Acknowledged: false, Listen: "127.0.0.1:0"})
	if err := svc2.Start(); err == nil {
		t.Fatal("Start while disabled should fail")
	}
}

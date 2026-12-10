// Package mitm implements the MITM Bridge (GOAL.md, adapted from
// 9Router (MIT), adapted to Go for Meguri).
//
// What it does: a loopback-only forward proxy that terminates TLS
// for clients that point at it (Antigravity / Copilot / Kiro IDE
// traffic), using a per-device local CA generated on this machine,
// then forwards the decrypted request to its original destination
// and returns the response. That is the whole bridge: intercept,
// forward, nothing else.
//
// What it does NOT do, on purpose:
//   - It never logs, stores, or replays request/response bodies,
//     headers, or credentials. Only a counter of intercepted
//     requests and the last destination host are kept, in memory.
//   - It never routes intercepted traffic through Meguri's router
//     or rewrites provider auth. To route through Meguri, point
//     the IDE at Meguri's /v1 endpoints directly instead.
//   - It never installs the CA into the OS or browser trust store.
//     The user downloads the CA certificate from the dashboard and
//     installs/trusts it themselves, on their own device only.
//
// Safety, by design (Arief, 2026-12-10):
//   - OFF by default. It never starts on its own: enabling requires
//     the user to tick the Risk Notice acknowledgement first, and
//     the acknowledgement is stored with the setting.
//   - Loopback only. The listener binds 127.0.0.1 (or ::1) and
//     refuses any other listen address, so no other machine can
//     reach the bridge.
//   - The CA private key lives in one file, mode 0600, under the
//     Meguri data dir (<data>/mitm/ca-key.pem). It is generated
//     once per device and never logged, never printed, never sent
//     anywhere. Only the public certificate is downloadable.
//   - Whoever enables the bridge is responsible for what it
//     intercepts. Decrypting traffic can violate an IDE's terms of
//     service and can expose credentials/tokens if the CA is
//     misused. That warning is shown in the UI before enabling,
//     returned by the API, and logged on every start.
package mitm

import (
	"bufio"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"log"
	"math/big"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/21xthSerenade/meguri/internal/db"
)

// Warning is the Risk Notice shown in the UI, returned by the API,
// and logged every time the bridge starts. It states plainly who
// carries the responsibility: the user who enables it, not the
// developer of Meguri.
const Warning = "The MITM Bridge decrypts HTTPS traffic on this device with a local CA certificate. " +
	"Intercepted traffic can include credentials and tokens, and intercepting may violate the " +
	"terms of service of the IDE or provider involved. " +
	"Use it only on your own device, only for your own accounts, preferably a spare account. " +
	"By enabling it you take full responsibility for what it intercepts. Meguri's developer is not responsible."

// DefaultListen is the loopback address the bridge listens on.
const DefaultListen = "127.0.0.1:18081"

// Config is the persisted MITM Bridge configuration.
type Config struct {
	Enabled      bool   `json:"enabled"`
	Acknowledged bool   `json:"acknowledged"`
	Listen       string `json:"listen"`
}

// DefaultConfig is OFF, unacknowledged, loopback only.
func DefaultConfig() Config {
	return Config{Enabled: false, Acknowledged: false, Listen: DefaultListen}
}

// Validate checks the listen address (loopback only) and refuses to
// enable the bridge without an explicit acknowledgement.
func (c Config) Validate() error {
	if c.Listen == "" {
		c.Listen = DefaultListen
	}
	host, port, err := net.SplitHostPort(c.Listen)
	if err != nil {
		return fmt.Errorf("mitm: invalid listen address %q: %w", c.Listen, err)
	}
	ip := net.ParseIP(host)
	if ip == nil || !ip.IsLoopback() {
		return fmt.Errorf("mitm: listen address must be loopback (127.0.0.1 or ::1), got %q", host)
	}
	if port == "" {
		return fmt.Errorf("mitm: listen address needs a port, got %q", c.Listen)
	}
	if c.Enabled && !c.Acknowledged {
		return fmt.Errorf("mitm: enabling requires acknowledging the Risk Notice first")
	}
	return nil
}

const settingKey = "mitm:config"

// Load reads the config from the SQLite settings KV. Missing or
// corrupt settings fall back to OFF, never to enabled.
func Load(ctx context.Context, d *db.DB) Config {
	cfg := DefaultConfig()
	if d == nil {
		return cfg
	}
	raw, found, err := d.GetSetting(ctx, settingKey)
	if err != nil || !found || raw == "" {
		return cfg
	}
	if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
		return DefaultConfig()
	}
	if cfg.Listen == "" {
		cfg.Listen = DefaultListen
	}
	return cfg
}

// Save persists the config (validated first).
func Save(ctx context.Context, d *db.DB, cfg Config) error {
	if d == nil {
		return fmt.Errorf("mitm: no database")
	}
	if err := cfg.Validate(); err != nil {
		return err
	}
	raw, err := json.Marshal(cfg)
	if err != nil {
		return err
	}
	return d.SetSetting(ctx, settingKey, string(raw))
}

// CA is the per-device local certificate authority.
type CA struct {
	Cert        *x509.Certificate
	Key         *ecdsa.PrivateKey
	CertPEM     []byte
	KeyPEM      []byte
	Fingerprint string // SHA-256 of the DER certificate, colon-separated hex
}

func fingerprintDER(der []byte) string {
	sum := sha256.Sum256(der)
	parts := make([]string, len(sum))
	for i, b := range sum {
		parts[i] = fmt.Sprintf("%02X", b)
	}
	return strings.Join(parts, ":")
}

func randomSerial() (*big.Int, error) {
	limit := new(big.Int).Lsh(big.NewInt(1), 128)
	return rand.Int(rand.Reader, limit)
}

// generateCA creates a fresh root CA (ECDSA P-256, 10 years).
func generateCA() (*CA, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, fmt.Errorf("mitm: generate CA key: %w", err)
	}
	serial, err := randomSerial()
	if err != nil {
		return nil, fmt.Errorf("mitm: CA serial: %w", err)
	}
	now := time.Now()
	tmpl := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: "Meguri Local MITM CA", Organization: []string{"Meguri (local only)"}},
		NotBefore:             now.Add(-time.Hour),
		NotAfter:              now.AddDate(10, 0, 0),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		IsCA:                  true,
		BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return nil, fmt.Errorf("mitm: create CA certificate: %w", err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		return nil, fmt.Errorf("mitm: parse CA certificate: %w", err)
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return nil, fmt.Errorf("mitm: marshal CA key: %w", err)
	}
	ca := &CA{
		Cert:        cert,
		Key:         key,
		CertPEM:     pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
		KeyPEM:      pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}),
		Fingerprint: fingerprintDER(der),
	}
	return ca, nil
}

// LoadOrCreateCA reads the CA from dir (ca.crt / ca-key.pem, key
// mode 0600), creating it once when it does not exist yet. A
// corrupt or mismatched pair fails loudly instead of silently
// re-keying, which would invalidate every leaf certificate and
// every trust the user already installed.
func LoadOrCreateCA(dir string) (*CA, error) {
	if dir == "" {
		return nil, fmt.Errorf("mitm: CA directory is empty")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("mitm: create CA dir: %w", err)
	}
	certPath := filepath.Join(dir, "ca.crt")
	keyPath := filepath.Join(dir, "ca-key.pem")
	certPEM, certErr := os.ReadFile(certPath)
	keyPEM, keyErr := os.ReadFile(keyPath)
	if certErr == nil && keyErr == nil {
		certBlock, _ := pem.Decode(certPEM)
		keyBlock, _ := pem.Decode(keyPEM)
		if certBlock == nil || keyBlock == nil {
			return nil, fmt.Errorf("mitm: CA files in %s are corrupt; delete them to regenerate", dir)
		}
		cert, err := x509.ParseCertificate(certBlock.Bytes)
		if err != nil {
			return nil, fmt.Errorf("mitm: parse CA certificate: %w", err)
		}
		key, err := x509.ParseECPrivateKey(keyBlock.Bytes)
		if err != nil {
			return nil, fmt.Errorf("mitm: parse CA key: %w", err)
		}
		return &CA{Cert: cert, Key: key, CertPEM: certPEM, KeyPEM: keyPEM, Fingerprint: fingerprintDER(certBlock.Bytes)}, nil
	}
	if (certErr == nil) != (keyErr == nil) {
		return nil, fmt.Errorf("mitm: only one of %s / %s exists; delete both to regenerate", certPath, keyPath)
	}
	if certErr != nil && !os.IsNotExist(certErr) {
		return nil, fmt.Errorf("mitm: read CA certificate: %w", certErr)
	}
	if keyErr != nil && !os.IsNotExist(keyErr) {
		return nil, fmt.Errorf("mitm: read CA key: %w", keyErr)
	}
	ca, err := generateCA()
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(certPath, ca.CertPEM, 0o644); err != nil {
		return nil, fmt.Errorf("mitm: write CA certificate: %w", err)
	}
	if err := os.WriteFile(keyPath, ca.KeyPEM, 0o600); err != nil {
		return nil, fmt.Errorf("mitm: write CA key: %w", err)
	}
	return ca, nil
}

// Leaf returns a leaf certificate for host, signed by the CA.
// Leaves are cached per host and valid for 1 year.
func (ca *CA) Leaf(host string) (tls.Certificate, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return tls.Certificate{}, fmt.Errorf("mitm: generate leaf key: %w", err)
	}
	serial, err := randomSerial()
	if err != nil {
		return tls.Certificate{}, fmt.Errorf("mitm: leaf serial: %w", err)
	}
	now := time.Now()
	tmpl := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: host, Organization: []string{"Meguri MITM (local)"}},
		NotBefore:             now.Add(-time.Hour),
		NotAfter:              now.AddDate(1, 0, 0),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
	}
	if ip := net.ParseIP(host); ip != nil {
		tmpl.IPAddresses = []net.IP{ip}
	} else {
		tmpl.DNSNames = []string{host}
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, ca.Cert, &key.PublicKey, ca.Key)
	if err != nil {
		return tls.Certificate{}, fmt.Errorf("mitm: create leaf certificate for %s: %w", host, err)
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return tls.Certificate{}, fmt.Errorf("mitm: marshal leaf key: %w", err)
	}
	leaf, err := tls.X509KeyPair(
		pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
		pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}),
	)
	if err != nil {
		return tls.Certificate{}, fmt.Errorf("mitm: leaf key pair for %s: %w", host, err)
	}
	leaf.Leaf, _ = x509.ParseCertificate(der)
	return leaf, nil
}

// Service is the live MITM Bridge: a loopback-only forward proxy
// with TLS interception.
type Service struct {
	mu          sync.Mutex
	dir         string
	cfg         Config
	ca          *CA
	leafCache   map[string]tls.Certificate
	ln          net.Listener
	httpSrv     *http.Server
	intercepted atomic.Int64
	lastHost    string
	// UpstreamRoots, when set, replaces the system roots for
	// verifying upstream servers. Nil means system roots. It is a
	// test hook (local TLS test servers) and nothing else sets it.
	UpstreamRoots *x509.CertPool
}

// NewService builds a Service. dir is the per-device directory
// holding the CA (a "mitm" subdirectory of the data dir).
func NewService(dir string, cfg Config) *Service {
	if cfg.Listen == "" {
		cfg.Listen = DefaultListen
	}
	return &Service{dir: dir, cfg: cfg, leafCache: map[string]tls.Certificate{}}
}

// Config returns a copy of the live config.
func (s *Service) Config() Config {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cfg
}

// Update replaces the live config. It does not start or stop the
// listener; use Start/Stop for that.
func (s *Service) Update(cfg Config) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if cfg.Listen == "" {
		cfg.Listen = DefaultListen
	}
	s.cfg = cfg
}

// EnsureCA loads or creates the CA without starting the bridge.
// It is how the dashboard's "Generate CA" button works.
func (s *Service) EnsureCA() (*CA, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ca != nil {
		return s.ca, nil
	}
	ca, err := LoadOrCreateCA(s.dir)
	if err != nil {
		return nil, err
	}
	s.ca = ca
	return ca, nil
}

// CACertPEM returns the public CA certificate, if one exists yet.
// The private key is never returned by any method.
func (s *Service) CACertPEM() ([]byte, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ca == nil {
		return nil, false
	}
	return s.ca.CertPEM, true
}

// Fingerprint returns the CA SHA-256 fingerprint, or "".
func (s *Service) Fingerprint() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ca == nil {
		return ""
	}
	return s.ca.Fingerprint
}

// Listening reports whether the bridge listener is up.
func (s *Service) Listening() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.ln != nil
}

// Addr returns the listener address, or "" when stopped.
func (s *Service) Addr() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ln == nil {
		return ""
	}
	return s.ln.Addr().String()
}

// Intercepted returns how many requests have been intercepted and
// forwarded since this process started.
func (s *Service) Intercepted() int64 { return s.intercepted.Load() }

// LastHost returns the last intercepted destination host, or "".
// No paths, headers, or bodies are ever recorded.
func (s *Service) LastHost() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lastHost
}

// Start enables the bridge: load/create the CA, bind loopback, and
// serve. Enabling without acknowledgement is refused. Starting
// twice is a no-op. The Risk Notice is logged on every start.
func (s *Service) Start() error {
	s.mu.Lock()
	if s.ln != nil {
		s.mu.Unlock()
		return nil
	}
	cfg := s.cfg
	s.mu.Unlock()
	if !cfg.Enabled {
		return fmt.Errorf("mitm: bridge is disabled")
	}
	if err := cfg.Validate(); err != nil {
		return err
	}
	ca, err := s.EnsureCA()
	if err != nil {
		return err
	}
	_ = ca
	ln, err := net.Listen("tcp", cfg.Listen)
	if err != nil {
		return fmt.Errorf("mitm: listen %s: %w", cfg.Listen, err)
	}
	srv := &http.Server{Handler: http.HandlerFunc(s.handleProxy)}
	s.mu.Lock()
	s.ln = ln
	s.httpSrv = srv
	s.mu.Unlock()
	go func() {
		_ = srv.Serve(ln)
	}()
	log.Printf("WARNING: MITM Bridge enabled on %s (CA fingerprint %s). %s", cfg.Listen, s.Fingerprint(), Warning)
	return nil
}

// Stop shuts the listener down. Stopping a stopped bridge is a
// no-op. The CA files are kept, so re-enabling later reuses the
// same CA the user already trusted.
func (s *Service) Stop() error {
	s.mu.Lock()
	srv := s.httpSrv
	ln := s.ln
	s.ln = nil
	s.httpSrv = nil
	s.mu.Unlock()
	if srv != nil {
		_ = srv.Close()
	}
	if ln != nil {
		_ = ln.Close()
	}
	return nil
}

// Status is the JSON status the dashboard and the proxy endpoint
// report. It always carries the warning text.
func (s *Service) Status() map[string]any {
	cfg := s.Config()
	_, caExists := s.CACertPEM()
	return map[string]any{
		"available":      true,
		"enabled":        cfg.Enabled,
		"acknowledged":   cfg.Acknowledged,
		"listening":      s.Listening(),
		"listen":         cfg.Listen,
		"ca_exists":      caExists,
		"ca_fingerprint": s.Fingerprint(),
		"intercepted":    s.Intercepted(),
		"last_host":      s.LastHost(),
		"warning":        Warning,
		"logging":        "off: intercepted requests are forwarded only. Bodies, headers and credentials are never logged or stored.",
	}
}

// --- proxy handling ---

// handleProxy is the bridge entry point: CONNECT for HTTPS
// interception, absolute-form requests for plain HTTP forwarding.
// Anything else (a direct request to the bridge) is a 400 with an
// explanation, not a silent pass-through.
func (s *Service) handleProxy(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodConnect {
		s.handleCONNECT(w, r)
		return
	}
	if r.URL != nil && r.URL.IsAbs() {
		s.forward(w, r, r.URL.Host)
		return
	}
	http.Error(w, "meguri MITM Bridge: configure this address as your HTTP/HTTPS proxy; direct requests are not served", http.StatusBadRequest)
}

// handleCONNECT answers the tunnel request, then terminates TLS
// with a leaf certificate for the target host and serves the
// decrypted HTTP over that connection.
func (s *Service) handleCONNECT(w http.ResponseWriter, r *http.Request) {
	host := r.URL.Host
	if host == "" {
		host = r.Host
	}
	h, _, err := net.SplitHostPort(host)
	if err != nil {
		h = host
	}
	hj, ok := w.(http.Hijacker)
	if !ok {
		http.Error(w, "mitm: hijacking not supported", http.StatusInternalServerError)
		return
	}
	conn, bufrw, err := hj.Hijack()
	if err != nil {
		http.Error(w, "mitm: hijack failed: "+err.Error(), http.StatusInternalServerError)
		return
	}
	if _, err := bufrw.WriteString("HTTP/1.1 200 Connection Established\r\n\r\n"); err != nil {
		_ = conn.Close()
		return
	}
	if err := bufrw.Flush(); err != nil {
		_ = conn.Close()
		return
	}
	tlsConn := tls.Server(&bufferedConn{Conn: conn, r: bufrw.Reader}, &tls.Config{
		GetCertificate: func(hi *tls.ClientHelloInfo) (*tls.Certificate, error) {
			name := hi.ServerName
			if name == "" {
				name = h
			}
			return s.leaf(name)
		},
	})
	// Serve exactly this one TLS connection, then close it. The
	// listener below only reports the connection closed once the
	// serving goroutine has finished with it, so Serve cannot
	// return (and close the connection) while the TLS handshake
	// or a request is still in flight.
	tracked := &trackedConn{Conn: tlsConn, done: make(chan struct{})}
	one := &singleConnListener{conn: tracked}
	_ = (&http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		s.forward(w, req, host)
	})}).Serve(one)
	_ = tracked.Close()
}

// leaf returns a cached leaf certificate for host.
func (s *Service) leaf(host string) (*tls.Certificate, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ca == nil {
		return nil, fmt.Errorf("mitm: no CA loaded")
	}
	if cert, ok := s.leafCache[host]; ok {
		return &cert, nil
	}
	cert, err := s.ca.Leaf(host)
	if err != nil {
		return nil, err
	}
	s.leafCache[host] = cert
	return &cert, nil
}

// forward sends the (decrypted) request to its original
// destination over verified TLS (or plain HTTP for http://
// targets) and returns the response. Only the destination host
// and a counter are recorded; nothing about the request itself
// is logged or stored.
func (s *Service) forward(w http.ResponseWriter, r *http.Request, host string) {
	s.intercepted.Add(1)
	s.mu.Lock()
	if h, _, err := net.SplitHostPort(host); err == nil {
		s.lastHost = h
	} else {
		s.lastHost = host
	}
	s.mu.Unlock()
	target := &url.URL{Scheme: "https", Host: host}
	if r.URL != nil && r.URL.Scheme == "http" {
		target.Scheme = "http"
	}
	rp := &httputil.ReverseProxy{
		Director: func(req *http.Request) {
			req.URL.Scheme = target.Scheme
			req.URL.Host = target.Host
			req.Host = target.Host
		},
		Transport: &http.Transport{
			Proxy: nil,
			TLSClientConfig: &tls.Config{
				RootCAs:    s.UpstreamRoots,
				MinVersion: tls.VersionTLS12,
			},
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			http.Error(w, "mitm: upstream request failed: "+err.Error(), http.StatusBadGateway)
		},
	}
	rp.ServeHTTP(w, r)
}

// bufferedConn is a net.Conn whose reads first drain the hijack
// bufio reader: the TLS ClientHello may already sit in that buffer
// when CONNECT is answered, and handing the raw conn to tls.Server
// would lose it and hang the handshake.
type bufferedConn struct {
	net.Conn
	r *bufio.Reader
}

func (c *bufferedConn) Read(p []byte) (int, error) { return c.r.Read(p) }

// trackedConn closes its done channel exactly once when the
// connection is closed, so the single-connection listener knows
// the serving goroutine has finished with it.
type trackedConn struct {
	net.Conn
	done chan struct{}
	once sync.Once
}

func (c *trackedConn) Close() error {
	c.once.Do(func() { close(c.done) })
	return c.Conn.Close()
}

// singleConnListener is a net.Listener that yields exactly one
// accepted connection. Later Accepts block until that connection
// is closed, then report ErrServerClosed; Close is a no-op, so
// http.Server cannot close the connection out from under the
// serving goroutine.
type singleConnListener struct {
	conn *trackedConn
	once sync.Once
}

func (l *singleConnListener) Accept() (net.Conn, error) {
	var c net.Conn
	l.once.Do(func() { c = l.conn })
	if c != nil {
		return c, nil
	}
	<-l.conn.done
	return nil, http.ErrServerClosed
}

func (l *singleConnListener) Close() error { return nil }

func (l *singleConnListener) Addr() net.Addr {
	if l.conn != nil {
		return l.conn.LocalAddr()
	}
	return nil
}

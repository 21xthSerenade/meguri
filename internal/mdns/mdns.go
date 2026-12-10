// Package mdns implements Meguri LAN discovery (C27, v0.3.1): this
// device advertises itself as a `_meguri._tcp` service on the local
// network, and scans the same network for other Meguri devices, using
// mDNS / DNS-SD (RFC 6762/6763) through github.com/grandcat/zeroconf
// (pure Go, no cgo, no system daemon).
//
// The two halves are deliberately separate and opt-in:
//
//   - Advertising only starts when the caller asks for it. serve3
//     starts it only with --allow-lan on a LAN-reachable listen
//     address: a localhost-only server must never announce an address
//     no other device can reach.
//   - Browsing never advertises anything. It is on-demand only: a
//     Scan runs for a few seconds when the user taps "Scan for
//     devices" (or the API asks), then stops. There is no background
//     multicast traffic while the dashboard just sits there.
//
// A discovered peer is only an address + a version: pairing still
// needs the 6-digit code from the other device (see
// internal/api/auth.go, handleAuthPairRedeem). Discovery never
// authenticates anything by itself.
package mdns

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/grandcat/zeroconf"
)

// ServiceType is the DNS-SD service type every Meguri device
// advertises and browses for. ServiceDomain is the mDNS domain.
const (
	ServiceType   = "_meguri._tcp"
	ServiceDomain = "local."
)

// TXT record keys carried on the advertised service.
const (
	txtVersion = "version"
	txtDevice  = "device"
)

// Scan timeouts: the API default, and the hard cap a caller can ask
// for. A scan is a short user-initiated browse, not a standing watch.
const (
	DefaultScanTimeout = 5 * time.Second
	MaxScanTimeout     = 15 * time.Second
	MinScanTimeout     = 1 * time.Second
)

// peerTTL is how long a discovered peer stays listed without being
// seen again. mDNS records carry a 120s TTL, so a peer that stops
// answering drops off the list after about that long. A var (not a
// const) so tests can shrink it.
var peerTTL = 120 * time.Second

// Peer is one Meguri device found on the LAN. URL is the dashboard
// address to open in a browser (IPv4 preferred: a phone browser
// reaches a plain IPv4 LAN address with no zone id).
type Peer struct {
	Instance  string    `json:"instance"`
	Host      string    `json:"host"`
	Addresses []string  `json:"addresses"`
	Port      int       `json:"port"`
	Version   string    `json:"version"`
	DeviceID  string    `json:"device_id,omitempty"`
	URL       string    `json:"url"`
	LastSeen  time.Time `json:"last_seen"`
}

// Service owns one device's mDNS state: the optional advertisement
// and the cache of peers found by scans.
type Service struct {
	mu sync.Mutex

	server    *zeroconf.Server
	instance  string
	deviceID  string
	advertise bool

	peers map[string]*Peer
}

// New returns a Service that advertises nothing and has found no
// peers yet. Call Advertise to start announcing, Scan to browse.
func New() *Service {
	return &Service{peers: map[string]*Peer{}}
}

// DeviceID derives a short stable id for this device from its device
// key (the same key that encrypts API keys at rest). Only the first
// 12 hex chars of its SHA-256 are ever published — enough to tell
// two same-hostname devices apart and to recognise our own
// advertisement, never enough to reconstruct the key.
func DeviceID(deviceKey []byte) string {
	if len(deviceKey) == 0 {
		return ""
	}
	sum := sha256.Sum256(deviceKey)
	return hex.EncodeToString(sum[:])[:12]
}

// InstanceName builds the mDNS instance name for a device:
// "Meguri-<hostname>-<device-suffix>". Dots are stripped from the
// hostname (a dot would split the name into DNS labels), anything
// that is not a letter, digit or dash becomes a dash, and the name
// is capped so the full service instance name stays well under the
// 63-byte DNS label limit.
func InstanceName(hostname, deviceID string) string {
	var b strings.Builder
	for _, r := range hostname {
		switch {
		case r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-':
			b.WriteRune(r)
		default:
			b.WriteRune('-')
		}
	}
	host := strings.Trim(b.String(), "-")
	for strings.Contains(host, "--") {
		host = strings.ReplaceAll(host, "--", "-")
	}
	if len(host) > 32 {
		host = host[:32]
		host = strings.TrimRight(host, "-")
	}
	if host == "" {
		host = "meguri"
	}
	name := "Meguri-" + host
	if short := shortDeviceID(deviceID); short != "" {
		name += "-" + short
	}
	return name
}

// shortDeviceID keeps the first 6 alphanumeric chars of a device id
// for the instance-name suffix.
func shortDeviceID(deviceID string) string {
	var b strings.Builder
	for _, r := range deviceID {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' {
			b.WriteRune(r)
			if b.Len() == 6 {
				break
			}
		}
	}
	return b.String()
}

// MulticastInterfaces returns the names of the interfaces mDNS can
// use on this device (up + multicast-capable), mirroring zeroconf's
// own selection. Empty means discovery cannot work here at all —
// the API reports that honestly instead of running a scan that
// could never hear anything.
func MulticastInterfaces() []string {
	var out []string
	ifaces, err := net.Interfaces()
	if err != nil {
		return out
	}
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagMulticast == 0 {
			continue
		}
		out = append(out, iface.Name)
	}
	return out
}

// Advertise starts announcing this device as a _meguri._tcp service
// on the given dashboard port, with the app version and device id in
// the TXT record. Advertising an already-advertising service
// restarts it with the new values. An error (e.g. no multicast
// interface on this device) leaves advertising off; the caller logs
// it and keeps serving — pairing still works with a manual LAN
// address.
func (s *Service) Advertise(instance string, port int, deviceID, version string) error {
	if strings.TrimSpace(instance) == "" {
		return fmt.Errorf("mdns: instance name is empty")
	}
	if port <= 0 || port > 65535 {
		return fmt.Errorf("mdns: invalid port %d", port)
	}
	text := []string{}
	if strings.TrimSpace(version) != "" {
		text = append(text, txtVersion+"="+strings.TrimSpace(version))
	}
	if strings.TrimSpace(deviceID) != "" {
		text = append(text, txtDevice+"="+strings.TrimSpace(deviceID))
	}
	server, err := zeroconf.Register(instance, ServiceType, ServiceDomain, port, text, nil)
	if err != nil {
		return fmt.Errorf("mdns: advertise %q: %w", instance, err)
	}
	s.mu.Lock()
	if s.server != nil {
		s.server.Shutdown()
	}
	s.server = server
	s.instance = instance
	s.deviceID = strings.TrimSpace(deviceID)
	s.advertise = true
	s.mu.Unlock()
	return nil
}

// StopAdvertising stops the announcement, if any. The peer cache is
// kept: stopping our own advertisement does not erase devices we
// already found.
func (s *Service) StopAdvertising() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.server != nil {
		s.server.Shutdown()
		s.server = nil
	}
	s.advertise = false
	s.instance = ""
	s.deviceID = ""
}

// Advertising reports whether this device is announcing itself
// right now.
func (s *Service) Advertising() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.advertise
}

// AdvertisedInstance is the instance name being announced, or ""
// when not advertising.
func (s *Service) AdvertisedInstance() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.instance
}

// Close stops advertising. Scans are short-lived and stop on their
// own timeout, so there is nothing else to shut down.
func (s *Service) Close() { s.StopAdvertising() }

// clampScanTimeout applies the default and the cap to a requested
// scan length.
func clampScanTimeout(d time.Duration) time.Duration {
	if d <= 0 {
		return DefaultScanTimeout
	}
	if d < MinScanTimeout {
		return MinScanTimeout
	}
	if d > MaxScanTimeout {
		return MaxScanTimeout
	}
	return d
}

// Scan browses for _meguri._tcp services for up to timeout (default
// 5s, capped at 15s), merges everything it hears into the peer
// cache, and returns the cache snapshot. It returns an error only
// when browsing itself cannot start (no multicast interface, no
// usable socket); a quiet network simply returns an empty list —
// the API reports that as "no peers found", not as a failure.
func (s *Service) Scan(ctx context.Context, timeout time.Duration) ([]Peer, error) {
	timeout = clampScanTimeout(timeout)
	resolver, err := zeroconf.NewResolver()
	if err != nil {
		return nil, fmt.Errorf("mdns: cannot browse: %w", err)
	}
	entries := make(chan *zeroconf.ServiceEntry)
	scanCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	if err := resolver.Browse(scanCtx, ServiceType, ServiceDomain, entries); err != nil {
		return nil, fmt.Errorf("mdns: browse: %w", err)
	}
	// Browse is non-blocking: entries arrive until the context
	// expires and zeroconf closes the channel. When the context
	// fires, drain briefly (an answer may already be in flight)
	// then return whatever was found.
	grace := time.NewTimer(300 * time.Millisecond)
	defer grace.Stop()
	for {
		select {
		case e, ok := <-entries:
			if !ok {
				return s.Peers(), nil
			}
			s.mergeEntry(e)
		case <-scanCtx.Done():
			select {
			case e, ok := <-entries:
				if ok {
					s.mergeEntry(e)
				}
			case <-grace.C:
				return s.Peers(), nil
			}
		}
	}
}

// Peers returns the cached peers, dropping any not seen for longer
// than peerTTL, sorted by instance name. It never triggers a scan:
// the UI shows the last scan's result until the user scans again.
func (s *Service) Peers() []Peer {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	out := make([]Peer, 0, len(s.peers))
	for key, p := range s.peers {
		if now.Sub(p.LastSeen) > peerTTL {
			delete(s.peers, key)
			continue
		}
		out = append(out, *p)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Instance < out[j].Instance })
	return out
}

// mergeEntry folds one browse result into the peer cache. Our own
// advertisement is skipped (by instance name, and by device id in
// case the name ever differs): the list is for *other* devices.
// Entries without an address are useless as a peer — the UI could
// not link to them — so they only refresh the last-seen of a peer
// we already know.
func (s *Service) mergeEntry(e *zeroconf.ServiceEntry) {
	if e == nil || e.Port <= 0 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if e.Instance == s.instance && s.instance != "" {
		return
	}
	txt := parseTXT(e.Text)
	if s.deviceID != "" && txt[txtDevice] != "" && txt[txtDevice] == s.deviceID {
		return
	}
	addrs := entryAddresses(e)
	p, known := s.peers[e.Instance]
	if !known {
		if len(addrs) == 0 {
			return
		}
		p = &Peer{
			Instance: e.Instance,
			Host:     strings.TrimSuffix(e.HostName, "."),
			Port:     e.Port,
			Version:  txt[txtVersion],
			DeviceID: txt[txtDevice],
		}
		s.peers[e.Instance] = p
	}
	p.LastSeen = time.Now()
	if e.Port != 0 {
		p.Port = e.Port
	}
	if v := txt[txtVersion]; v != "" {
		p.Version = v
	}
	if d := txt[txtDevice]; d != "" {
		p.DeviceID = d
	}
	if h := strings.TrimSuffix(e.HostName, "."); h != "" {
		p.Host = h
	}
	for _, a := range addrs {
		found := false
		for _, old := range p.Addresses {
			if old == a {
				found = true
				break
			}
		}
		if !found {
			p.Addresses = append(p.Addresses, a)
		}
	}
	sort.Strings(p.Addresses)
	p.URL = peerURL(p.Addresses, p.Port)
}

// entryAddresses collects the entry's IPs as strings, IPv4 first
// (the URL prefers IPv4), skipping loopback addresses: a peer that
// only lists 127.0.0.1 is its own loopback, unreachable from here.
func entryAddresses(e *zeroconf.ServiceEntry) []string {
	var out []string
	for _, ip := range e.AddrIPv4 {
		if ip == nil || ip.IsLoopback() {
			continue
		}
		out = append(out, ip.String())
	}
	for _, ip := range e.AddrIPv6 {
		if ip == nil || ip.IsLoopback() {
			continue
		}
		out = append(out, ip.String())
	}
	return out
}

// peerURL builds the dashboard URL from the first address: IPv4
// first (entryAddresses already orders them), IPv6 bracketed.
func peerURL(addresses []string, port int) string {
	if len(addresses) == 0 || port <= 0 {
		return ""
	}
	host := addresses[0]
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	return fmt.Sprintf("http://%s:%d", host, port)
}

// parseTXT turns ["k=v", "flag"] into a map. A bare key with no '='
// is kept with an empty value.
func parseTXT(text []string) map[string]string {
	out := map[string]string{}
	for _, kv := range text {
		if kv == "" {
			continue
		}
		if k, v, ok := strings.Cut(kv, "="); ok {
			out[k] = v
		} else {
			out[kv] = ""
		}
	}
	return out
}

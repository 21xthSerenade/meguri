package mdns

import (
	"context"
	"fmt"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/grandcat/zeroconf"
)

func TestInstanceName(t *testing.T) {
	cases := []struct {
		host, device, want string
	}{
		{"myphone", "abcdef123456", "Meguri-myphone-abcdef"},
		{"my.phone.local", "", "Meguri-my-phone-local"},
		{"My Phone!", "A1B2C3D4E5F6", "Meguri-My-Phone-A1B2C3"},
		{"", "", "Meguri-meguri"},
		{"---", "", "Meguri-meguri"},
		{"a-very-long-hostname-that-keeps-going-and-going-forever", "", "Meguri-a-very-long-hostname-that-keeps"},
	}
	for _, c := range cases {
		got := InstanceName(c.host, c.device)
		if got != c.want {
			t.Errorf("InstanceName(%q, %q) = %q, want %q", c.host, c.device, got, c.want)
		}
		if strings.Contains(got, ".") || strings.Contains(got, " ") {
			t.Errorf("InstanceName(%q, %q) = %q: must not contain dots or spaces", c.host, c.device, got)
		}
	}
}

func TestDeviceID(t *testing.T) {
	if got := DeviceID(nil); got != "" {
		t.Errorf("DeviceID(nil) = %q, want empty", got)
	}
	a := DeviceID([]byte("key-one"))
	b := DeviceID([]byte("key-one"))
	c := DeviceID([]byte("key-two"))
	if a == "" || len(a) != 12 {
		t.Errorf("DeviceID = %q, want 12 hex chars", a)
	}
	if a != b {
		t.Errorf("DeviceID is not stable: %q vs %q", a, b)
	}
	if a == c {
		t.Errorf("DeviceID collides for different keys: %q", a)
	}
}

func TestClampScanTimeout(t *testing.T) {
	if got := clampScanTimeout(0); got != DefaultScanTimeout {
		t.Errorf("clamp(0) = %v, want %v", got, DefaultScanTimeout)
	}
	if got := clampScanTimeout(100 * time.Millisecond); got != MinScanTimeout {
		t.Errorf("clamp(100ms) = %v, want %v", got, MinScanTimeout)
	}
	if got := clampScanTimeout(time.Hour); got != MaxScanTimeout {
		t.Errorf("clamp(1h) = %v, want %v", got, MaxScanTimeout)
	}
	if got := clampScanTimeout(3 * time.Second); got != 3*time.Second {
		t.Errorf("clamp(3s) = %v, want 3s", got)
	}
}

func TestParseTXT(t *testing.T) {
	got := parseTXT([]string{"version=v0.3.1", "device=abc123", "bare", ""})
	if got["version"] != "v0.3.1" || got["device"] != "abc123" || got["bare"] != "" {
		t.Errorf("parseTXT = %v", got)
	}
}

func entry(instance string, port int, addrs []string, text []string) *zeroconf.ServiceEntry {
	e := zeroconf.NewServiceEntry(instance, ServiceType, ServiceDomain)
	e.HostName = "phone.local."
	e.Port = port
	e.Text = text
	for _, a := range addrs {
		ip := net.ParseIP(a)
		if ip.To4() != nil {
			e.AddrIPv4 = append(e.AddrIPv4, ip)
		} else {
			e.AddrIPv6 = append(e.AddrIPv6, ip)
		}
	}
	return e
}

func TestMergeDedupesAndPrefersIPv4URL(t *testing.T) {
	s := New()
	s.mergeEntry(entry("Meguri-phone-abc123", 8080, []string{"192.168.1.10", "fe80::1"}, []string{"version=v0.3.1", "device=abc123"}))
	// Same instance again with a new address: merged, not duplicated.
	s.mergeEntry(entry("Meguri-phone-abc123", 8080, []string{"192.168.1.11"}, []string{"version=v0.3.1"}))
	// Address-less entry: no new peer, only refreshes the known one.
	s.mergeEntry(entry("Meguri-ghost-000000", 8080, nil, nil))
	peers := s.Peers()
	if len(peers) != 1 {
		t.Fatalf("Peers() = %d peers, want 1: %+v", len(peers), peers)
	}
	p := peers[0]
	if len(p.Addresses) != 3 {
		t.Errorf("addresses = %v, want 3 merged", p.Addresses)
	}
	if p.URL != "http://192.168.1.10:8080" {
		t.Errorf("URL = %q, want the IPv4 address first", p.URL)
	}
	if p.Version != "v0.3.1" || p.DeviceID != "abc123" {
		t.Errorf("peer = %+v", p)
	}
}

func TestMergeSkipsLoopbackAddresses(t *testing.T) {
	s := New()
	s.mergeEntry(entry("Meguri-lo-000000", 8080, []string{"127.0.0.1"}, nil))
	if peers := s.Peers(); len(peers) != 0 {
		t.Errorf("loopback-only entry became a peer: %+v", peers)
	}
}

func TestMergeSkipsSelf(t *testing.T) {
	s := New()
	s.instance = "Meguri-mine-abcdef"
	s.deviceID = "abcdef123456"
	// Same instance name as ours.
	s.mergeEntry(entry("Meguri-mine-abcdef", 8080, []string{"192.168.1.20"}, []string{"device=abcdef123456"}))
	// Different instance name, same device id (e.g. renamed).
	s.mergeEntry(entry("Meguri-other-abcdef", 8080, []string{"192.168.1.20"}, []string{"device=abcdef123456"}))
	if peers := s.Peers(); len(peers) != 0 {
		t.Errorf("own advertisement was not filtered: %+v", peers)
	}
}

func TestPeersExpire(t *testing.T) {
	oldTTL := peerTTL
	peerTTL = 50 * time.Millisecond
	defer func() { peerTTL = oldTTL }()
	s := New()
	s.mergeEntry(entry("Meguri-old-000000", 8080, []string{"192.168.1.30"}, nil))
	if len(s.Peers()) != 1 {
		t.Fatal("peer missing right after merge")
	}
	time.Sleep(80 * time.Millisecond)
	if peers := s.Peers(); len(peers) != 0 {
		t.Errorf("stale peer did not expire: %+v", peers)
	}
}

// multicastUsable probes whether this machine can actually send and
// receive a multicast packet, on a scratch group/port (never the
// real mDNS one, so the probe cannot disturb a real responder). The
// VM sandbox blocks multicast sends (sendto: operation not
// permitted) even as root, so a live discovery test would fail here
// for environmental reasons, not code reasons — callers skip with
// the reason instead of failing.
func multicastUsable() bool {
	group := net.ParseIP("224.0.0.252")
	addr := &net.UDPAddr{IP: group, Port: 55353}
	c, err := net.ListenMulticastUDP("udp4", nil, addr)
	if err != nil {
		return false
	}
	defer c.Close()
	_ = c.SetReadDeadline(time.Now().Add(1500 * time.Millisecond))
	sender, err := net.DialUDP("udp4", nil, addr)
	if err != nil {
		return false
	}
	defer sender.Close()
	if _, err := sender.Write([]byte("meguri-mdns-probe")); err != nil {
		return false
	}
	buf := make([]byte, 64)
	n, _, err := c.ReadFromUDP(buf)
	return err == nil && n > 0
}

// TestLiveDiscoverLoopback proves the real thing on this machine:
// two advertisers on the same LAN interface find each other through
// multicast, and a scan does not report the scanner itself. It needs
// a multicast-capable interface AND a network that lets multicast
// packets out; on a machine without either (e.g. this VM, whose
// sandbox blocks multicast sends) it skips with the reason instead
// of failing — a phone on Wi-Fi or a normal CI runner has both.
func TestLiveDiscoverLoopback(t *testing.T) {
	if !multicastUsable() {
		t.Skip("multicast send/receive does not work on this machine (sandbox blocks it); live discovery cannot be exercised here")
	}
	suffix := fmt.Sprintf("%d", time.Now().UnixNano()%100000)
	a := New()
	b := New()
	instA := "Meguri-test-a-" + suffix
	instB := "Meguri-test-b-" + suffix
	if err := a.Advertise(instA, 18091, "device-a-"+suffix, "v0.3.1-test"); err != nil {
		t.Skipf("advertise A failed (no multicast interface here?): %v", err)
	}
	defer a.Close()
	if err := b.Advertise(instB, 18092, "device-b-"+suffix, "v0.3.1-test"); err != nil {
		t.Skipf("advertise B failed (no multicast interface here?): %v", err)
	}
	defer b.Close()
	// Give the announcements a moment to be joinable before scanning.
	time.Sleep(500 * time.Millisecond)

	foundA, err := b.Scan(context.Background(), 5*time.Second)
	if err != nil {
		t.Skipf("scan from B failed (no multicast interface here?): %v", err)
	}
	foundB, err := a.Scan(context.Background(), 5*time.Second)
	if err != nil {
		t.Skipf("scan from A failed (no multicast interface here?): %v", err)
	}
	has := func(peers []Peer, instance string, port int) bool {
		for _, p := range peers {
			if p.Instance == instance && p.Port == port {
				return true
			}
		}
		return false
	}
	if !has(foundA, instA, 18091) {
		t.Errorf("B did not discover A: %v", peerSummary(foundA))
	}
	if !has(foundB, instB, 18092) {
		t.Errorf("A did not discover B: %v", peerSummary(foundB))
	}
	// Neither scan reports the scanner itself.
	if has(foundA, instB, 18092) {
		t.Errorf("B discovered itself: %v", peerSummary(foundA))
	}
	if has(foundB, instA, 18091) {
		t.Errorf("A discovered itself: %v", peerSummary(foundB))
	}
	// The discovered peer carries its TXT version and a usable URL.
	for _, p := range foundA {
		if p.Instance == instA {
			if p.Version != "v0.3.1-test" {
				t.Errorf("A version = %q, want v0.3.1-test", p.Version)
			}
			if !strings.HasPrefix(p.URL, "http://") || !strings.HasSuffix(p.URL, ":18091") {
				t.Errorf("A URL = %q, want http://<lan-ip>:18091", p.URL)
			}
		}
	}
}

func peerSummary(peers []Peer) string {
	var parts []string
	for _, p := range peers {
		parts = append(parts, fmt.Sprintf("%s:%d@%v", p.Instance, p.Port, p.Addresses))
	}
	return strings.Join(parts, ", ")
}

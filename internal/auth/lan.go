package auth

import (
	"net"
	"sort"
)

// LAN pairing help (C27). Meguri pairs two devices over the local
// network: the old device runs with --allow-lan and the new device
// calls the old device's LAN address. There is no mDNS/SSDP
// discovery in this slice: no mDNS library is vendored in go.mod,
// and adding a new network dependency for discovery alone is out
// of scope — so discovery stays LEFTOVER and this file provides the
// manual-address help instead: the server's own LAN addresses plus
// the guide the UI shows, and the redeem handler's localhost guard
// (see internal/api/auth.go) that catches a user who typed
// localhost on the new device.

// LANAddresses returns this device's private/LAN IPv4 addresses
// (RFC 1918 + link-local), sorted, deduplicated — the addresses a
// second device on the same Wi-Fi can reach this server at. Empty
// when the device has no LAN interface (e.g. a bare VM).
func LANAddresses() []string {
	var out []string
	ifaces, err := net.Interfaces()
	if err != nil {
		return out
	}
	seen := map[string]bool{}
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			ipnet, ok := a.(*net.IPNet)
			if !ok {
				continue
			}
			ip := ipnet.IP.To4()
			if ip == nil || ip.IsLoopback() {
				continue
			}
			if !ip.IsPrivate() && !ip.IsLinkLocalUnicast() {
				continue
			}
			if !seen[ip.String()] {
				seen[ip.String()] = true
				out = append(out, ip.String())
			}
		}
	}
	sort.Strings(out)
	return out
}

// LANPairGuide is the manual-address guide the pair/lan endpoint
// returns (and the UI shows when discovery finds nothing). <port>
// is the port the dashboard itself runs on — the UI fills it in
// from its own URL.
const LANPairGuide = "Pairing needs the NEW device to reach the OLD device over your Wi-Fi:\n" +
	"1. On the OLD device, start Meguri with --allow-lan (or it only listens on localhost).\n" +
	"2. On the OLD device, open Settings > Account & Sync and tap Generate to show a 6-digit code (valid 5 minutes).\n" +
	"3. On the NEW device, open the OLD device's LAN address in the browser — http://<LAN-IP>:<port> — NOT localhost. " +
	"Localhost on the new device points at the new device itself, so pairing can never work from there.\n" +
	"4. On the NEW device, enter the 6-digit code. The chats, accounts and memory move over encrypted; the code works once, then it is gone."

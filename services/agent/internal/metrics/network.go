package metrics

import (
	"net"
	"net/url"
	"sort"
	"strings"
	"time"
)

// nicCandidate is the subset of interface data used to pick the Wake-on-LAN MAC.
type nicCandidate struct {
	Index int
	Name  string
	MAC   net.HardwareAddr
	IPv4  []net.IP
}

// virtualNICHints are name fragments of adapters that can never receive a magic
// packet for this host (hypervisor switches, containers, VPN/tunnel devices).
var virtualNICHints = []string{
	"vethernet", "hyper-v", "virtualbox", "vmware", "vmnet", "vbox", "docker", "br-", "veth",
	"virbr", "lxc", "lxd", "podman", "cni", "flannel", "tailscale", "zerotier", "wireguard", "wg",
	"utun", "tun", "tap", "awdl", "llw", "bridge", "anpi", "ap1", "loopback", "bluetooth", "isatap",
	"teredo", "npcap", "wan miniport",
}

var wiredNICHints = []string{"ethernet", "eth", "enp", "eno", "ens", "enx", "lan"}
var wirelessNICHints = []string{"wi-fi", "wifi", "wlan", "wlp", "wireless", "wl"}

func hasAnyPrefixOrContains(name string, hints []string) bool {
	for _, h := range hints {
		if strings.HasPrefix(name, h) || strings.Contains(name, " "+h) || (len(h) > 3 && strings.Contains(name, h)) {
			return true
		}
	}
	return false
}

// usableMAC rejects addresses that cannot identify a real NIC: wrong length,
// all-zero, multicast/broadcast, and the 02:00:00:00:00:00 placeholder that
// privacy-restricted OS APIs (e.g. sandboxed macOS processes) return instead
// of the real hardware address.
func usableMAC(mac net.HardwareAddr) bool {
	if len(mac) != 6 || mac[0]&0x01 != 0 {
		return false
	}
	rest := mac[1]|mac[2]|mac[3]|mac[4]|mac[5] == 0
	return !(rest && (mac[0] == 0x00 || mac[0] == 0x02))
}

func isLocallyAdministered(mac net.HardwareAddr) bool {
	return len(mac) > 0 && mac[0]&0x02 != 0
}

// selectPrimaryMAC picks the MAC address a magic packet should target.
//
//  1. If an interface owns routedIP (the local address used to reach the control
//     plane) and has a 6-byte MAC, that is the NIC the LAN actually sees.
//  2. Otherwise (e.g. traffic flows over a MAC-less Tailscale tunnel) score the
//     physical-looking adapters: globally administered MAC, private IPv4 address,
//     wired over wireless, lowest interface index as a deterministic tie-break.
//
// Returns "" when no plausible adapter exists; the operator can set it manually.
func selectPrimaryMAC(cands []nicCandidate, routedIP net.IP) string {
	if routedIP != nil {
		for _, c := range cands {
			if !usableMAC(c.MAC) {
				continue
			}
			for _, ip := range c.IPv4 {
				if ip.Equal(routedIP) {
					return strings.ToUpper(c.MAC.String())
				}
			}
		}
	}

	type scored struct {
		c     nicCandidate
		score int
	}
	var list []scored
	for _, c := range cands {
		name := strings.ToLower(c.Name)
		if !usableMAC(c.MAC) || hasAnyPrefixOrContains(name, virtualNICHints) {
			continue
		}
		score := 0
		if !isLocallyAdministered(c.MAC) {
			score += 4
		}
		for _, ip := range c.IPv4 {
			if ip.IsPrivate() {
				score += 3
				break
			}
		}
		if len(c.IPv4) > 0 {
			score++
		}
		if hasAnyPrefixOrContains(name, wiredNICHints) {
			score += 2
		} else if hasAnyPrefixOrContains(name, wirelessNICHints) {
			score--
		}
		list = append(list, scored{c, score})
	}
	if len(list) == 0 {
		return ""
	}
	sort.SliceStable(list, func(i, j int) bool {
		if list[i].score != list[j].score {
			return list[i].score > list[j].score
		}
		return list[i].c.Index < list[j].c.Index
	})
	return strings.ToUpper(list[0].c.MAC.String())
}

// routedLocalIP returns the local IPv4 address the OS would use to reach the
// control plane. A UDP "dial" only consults the routing table; no packet is sent.
func routedLocalIP(serverURL string) net.IP {
	u, err := url.Parse(strings.TrimSpace(serverURL))
	if err != nil || u.Hostname() == "" {
		return nil
	}
	port := u.Port()
	if port == "" {
		port = "443"
		if u.Scheme == "http" || u.Scheme == "ws" {
			port = "80"
		}
	}
	d := net.Dialer{Timeout: 3 * time.Second}
	conn, err := d.Dial("udp4", net.JoinHostPort(u.Hostname(), port))
	if err != nil {
		return nil
	}
	defer conn.Close()
	if a, ok := conn.LocalAddr().(*net.UDPAddr); ok && !a.IP.IsLoopback() {
		return a.IP.To4()
	}
	return nil
}

func interfaceCandidates() []nicCandidate {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil
	}
	var out []nicCandidate
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		c := nicCandidate{Index: iface.Index, Name: iface.Name, MAC: iface.HardwareAddr}
		if addrs, err := iface.Addrs(); err == nil {
			for _, a := range addrs {
				if ipNet, ok := a.(*net.IPNet); ok {
					if ip4 := ipNet.IP.To4(); ip4 != nil && !ip4.IsLoopback() {
						c.IPv4 = append(c.IPv4, ip4)
					}
				}
			}
		}
		out = append(out, c)
	}
	return out
}

// PrimaryMAC returns the MAC of the adapter that should receive Wake-on-LAN
// packets for this host, preferring the one routing to serverURL.
func PrimaryMAC(serverURL string) string {
	return selectPrimaryMAC(interfaceCandidates(), routedLocalIP(serverURL))
}

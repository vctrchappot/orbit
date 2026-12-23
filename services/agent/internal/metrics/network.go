package metrics

import (
	"context"
	"net"
	"sort"
	"strings"
	"sync"
	"time"
)

// Interface kinds.
const (
	KindEthernet  = "ethernet"
	KindWiFi      = "wifi"
	KindTailscale = "tailscale"
	KindVirtual   = "virtual"
	KindOther     = "other"
)

// Address is one IPv4 address with the subnet it belongs to.
type Address struct {
	IP        string `json:"ip"`
	Prefix    int    `json:"prefix"`
	Broadcast string `json:"broadcast,omitempty"`
}

// Interface is one network adapter as this host sees it. Physical adapters are
// reported even while disconnected so a wired Wake-on-LAN port stays known.
type Interface struct {
	Name    string    `json:"name"`
	Kind    string    `json:"kind"`
	MAC     string    `json:"mac,omitempty"`
	Up      bool      `json:"up"`
	Default bool      `json:"default_route,omitempty"`
	IPv4    []Address `json:"ipv4,omitempty"`
	// PrivateMAC marks a locally administered (randomized or virtual) address.
	PrivateMAC bool `json:"private_mac,omitempty"`
	// Wake is the OS setting for waking on a magic packet: enabled, disabled or "".
	Wake string `json:"wake,omitempty"`
}

// linkInfo is what a platform collector knows beyond the standard library.
type linkInfo struct {
	kind string
	wake string
	// mac and down override the standard library where the OS hides or
	// misreports them (macOS).
	mac  string
	down bool
}

var virtualNICHints = []string{
	"vethernet", "hyper-v", "virtual", "vmware", "virtualbox", "vboxnet", "docker", "br-", "veth",
	"virbr", "lxc", "lxd", "podman", "cni", "flannel", "zerotier", "wireguard", "wg",
	"utun", "tun", "tap", "awdl", "llw", "bridge", "anpi", "ap1", "loopback", "bluetooth", "isatap",
	"gif", "stf", "nan",
}
var wirelessNICHints = []string{"wi-fi", "wifi", "wlan", "wlp", "wireless"}
var wiredNICHints = []string{"ethernet", "eth", "enp", "eno", "ens", "enx", "lan"}

var tailnet = &net.IPNet{IP: net.IPv4(100, 64, 0, 0), Mask: net.CIDRMask(10, 32)}

func hasAnyPrefixOrContains(name string, hints []string) bool {
	for _, h := range hints {
		if strings.HasPrefix(name, h) || (len(h) > 3 && strings.Contains(name, h)) {
			return true
		}
	}
	return false
}

func usableMAC(mac net.HardwareAddr) bool {
	if len(mac) != 6 {
		return false
	}
	s := strings.ToLower(mac.String())
	// macOS/iOS privacy placeholder and all-zero addresses are not wake targets.
	return s != "02:00:00:00:00:00" && s != "00:00:00:00:00:00"
}

func isLocallyAdministered(mac net.HardwareAddr) bool {
	return len(mac) > 0 && mac[0]&0x02 != 0
}

// classify decides the adapter kind. A Tailscale address wins over everything,
// then what the OS says, then the adapter's name.
func classify(name, osKind string, ips []net.IP) string {
	n := strings.ToLower(name)
	if strings.Contains(n, "tailscale") {
		return KindTailscale
	}
	for _, ip := range ips {
		if tailnet.Contains(ip) && (strings.HasPrefix(n, "utun") || strings.HasPrefix(n, "tun")) {
			return KindTailscale
		}
	}
	if hasAnyPrefixOrContains(n, virtualNICHints) {
		return KindVirtual
	}
	if osKind != "" {
		return osKind
	}
	switch {
	case hasAnyPrefixOrContains(n, wirelessNICHints):
		return KindWiFi
	case hasAnyPrefixOrContains(n, wiredNICHints):
		return KindEthernet
	}
	return KindOther
}

func broadcastOf(ip net.IP, mask net.IPMask) string {
	ip4 := ip.To4()
	if ip4 == nil {
		return ""
	}
	if len(mask) == net.IPv6len {
		mask = mask[12:]
	}
	if ones, bits := mask.Size(); bits != 32 || ones >= 31 {
		return ""
	}
	b := make(net.IP, 4)
	for i := range b {
		b[i] = ip4[i] | ^mask[i]
	}
	return b.String()
}

func physical(kind string) bool {
	return kind == KindEthernet || kind == KindWiFi || kind == KindOther
}

// lanScore ranks adapters by how likely the local network reaches this host
// through them: connected beats disconnected, then wired beats wireless.
func lanScore(i Interface) int {
	score := 0
	for _, a := range i.IPv4 {
		if ip := net.ParseIP(a.IP); ip != nil && ip.IsPrivate() {
			score += 20
			break
		}
	}
	switch i.Kind {
	case KindEthernet:
		score += 10
	case KindWiFi:
		score += 4
	}
	if i.Default {
		score += 3
	}
	if !i.PrivateMAC {
		score++
	}
	return score
}

// Ranked returns the physical adapters, best LAN candidate first.
func Ranked(ifaces []Interface) []Interface {
	var out []Interface
	for _, i := range ifaces {
		if physical(i.Kind) {
			out = append(out, i)
		}
	}
	sort.SliceStable(out, func(a, b int) bool { return lanScore(out[a]) > lanScore(out[b]) })
	return out
}

// WakeMAC picks the MAC address a magic packet should target, or "" when no
// physical adapter qualifies.
func WakeMAC(ifaces []Interface) string {
	for _, i := range Ranked(ifaces) {
		if i.MAC != "" {
			return i.MAC
		}
	}
	return ""
}

// orderedIPs lists LAN addresses first, then the tailnet address. Virtual
// adapters (Docker, Hyper-V) are left out.
func orderedIPs(ifaces []Interface) []string {
	var out []string
	add := func(list []Interface) {
		for _, i := range list {
			for _, a := range i.IPv4 {
				out = append(out, a.IP)
			}
		}
	}
	add(Ranked(ifaces))
	var ts []Interface
	for _, i := range ifaces {
		if i.Kind == KindTailscale {
			ts = append(ts, i)
		}
	}
	add(ts)
	return out
}

// routedLocalIP returns the source address of the default route. A UDP "dial"
// only consults the routing table; no packet is sent.
func routedLocalIP() net.IP {
	conn, err := net.Dial("udp4", "192.0.2.1:9")
	if err != nil {
		return nil
	}
	defer conn.Close()
	if a, ok := conn.LocalAddr().(*net.UDPAddr); ok && !a.IP.IsLoopback() {
		return a.IP.To4()
	}
	return nil
}

var linkCache struct {
	sync.Mutex
	at    time.Time
	links map[string]linkInfo
}

// links queries the OS at most every five minutes; it can mean running a tool.
func links(ctx context.Context) map[string]linkInfo {
	linkCache.Lock()
	defer linkCache.Unlock()
	if linkCache.links == nil || time.Since(linkCache.at) > 5*time.Minute {
		linkCache.links, linkCache.at = platformLinks(ctx), time.Now()
	}
	return linkCache.links
}

// Interfaces lists the host's adapters with their kind and subnets.
func Interfaces(ctx context.Context) []Interface {
	sys, err := net.Interfaces()
	if err != nil {
		return nil
	}
	info := links(ctx)
	routed := routedLocalIP()
	var out []Interface
	for _, s := range sys {
		if s.Flags&net.FlagLoopback != 0 {
			continue
		}
		up := s.Flags&net.FlagUp != 0 && s.Flags&net.FlagRunning != 0 && !info[s.Name].down
		var ips []net.IP
		var addrs []Address
		isDefault := false
		if list, err := s.Addrs(); err == nil && up {
			for _, a := range list {
				n, ok := a.(*net.IPNet)
				if !ok {
					continue
				}
				ip4 := n.IP.To4()
				if ip4 == nil || ip4.IsLoopback() || ip4.IsLinkLocalUnicast() {
					continue
				}
				ones, _ := n.Mask.Size()
				ips = append(ips, ip4)
				addrs = append(addrs, Address{IP: ip4.String(), Prefix: ones, Broadcast: broadcastOf(ip4, n.Mask)})
				if routed != nil && ip4.Equal(routed) {
					isDefault = true
				}
			}
		}
		li := info[s.Name]
		iface := Interface{
			Name: s.Name, Kind: classify(s.Name, li.kind, ips), Up: up,
			Default: isDefault, IPv4: addrs, Wake: li.wake,
		}
		hw := s.HardwareAddr
		if !usableMAC(hw) {
			hw, _ = net.ParseMAC(li.mac)
		}
		if usableMAC(hw) {
			iface.MAC = strings.ToUpper(hw.String())
			iface.PrivateMAC = isLocallyAdministered(hw)
		}
		// A bridge or virtual switch that carries the default route is how this
		// host reaches the network (Hyper-V external switch, Linux br0).
		if iface.Kind == KindVirtual && isDefault && iface.MAC != "" && hasPrivate(addrs) {
			iface.Kind = KindEthernet
		}
		// Disconnected virtual and unidentified ports are only noise.
		if len(addrs) == 0 && (iface.Kind != KindEthernet && iface.Kind != KindWiFi) {
			continue
		}
		out = append(out, iface)
	}
	return out
}

// PrimaryMAC returns the MAC of the adapter that should receive Wake-on-LAN
// packets for this host.
func PrimaryMAC(ctx context.Context) string {
	return WakeMAC(Interfaces(ctx))
}

func hasPrivate(addrs []Address) bool {
	for _, a := range addrs {
		if ip := net.ParseIP(a.IP); ip != nil && ip.IsPrivate() {
			return true
		}
	}
	return false
}

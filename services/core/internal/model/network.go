package model

import (
	"net"
	"slices"
	"strings"
)

// NetAddress and NetInterface mirror the agent's network report.
type NetAddress struct {
	IP        string `json:"ip"`
	Prefix    int    `json:"prefix"`
	Broadcast string `json:"broadcast,omitempty"`
}

type NetInterface struct {
	Name       string       `json:"name"`
	Kind       string       `json:"kind"`
	MAC        string       `json:"mac,omitempty"`
	Up         bool         `json:"up"`
	Default    bool         `json:"default_route,omitempty"`
	IPv4       []NetAddress `json:"ipv4,omitempty"`
	PrivateMAC bool         `json:"private_mac,omitempty"`
	Wake       string       `json:"wake,omitempty"`
}

const (
	NetEthernet  = "ethernet"
	NetWiFi      = "wifi"
	NetTailscale = "tailscale"
	NetVirtual   = "virtual"
)

var tailnetRange = &net.IPNet{IP: net.IPv4(100, 64, 0, 0), Mask: net.CIDRMask(10, 32)}

// Physical reports whether the adapter can be on the local network.
func (i NetInterface) Physical() bool { return i.Kind != NetTailscale && i.Kind != NetVirtual }

// DetectAddresses derives the LAN and Tailscale IPv4 address from an agent
// report. Agents older than 0.7 send only a flat, sorted address list, so that
// case ranks home-network ranges above the ones containers usually occupy.
func DetectAddresses(m *DeviceMetrics) (lan, tailscale string) {
	if m == nil {
		return "", ""
	}
	if len(m.Interfaces) > 0 {
		best := -1
		for _, i := range m.Interfaces {
			for _, a := range i.IPv4 {
				ip := net.ParseIP(a.IP)
				switch {
				case ip == nil:
				case i.Kind == NetTailscale:
					tailscale = a.IP
				case i.Physical() && ip.IsPrivate():
					score := 0
					if i.Default {
						score += 4
					}
					if i.Kind == NetEthernet {
						score += 2
					}
					if score > best {
						lan, best = a.IP, score
					}
				}
			}
		}
		return lan, tailscale
	}
	best := -1
	for _, s := range m.IPAddresses {
		ip := net.ParseIP(strings.TrimSpace(s)).To4()
		if ip == nil {
			continue
		}
		if tailnetRange.Contains(ip) {
			tailscale = ip.String()
			continue
		}
		if !ip.IsPrivate() {
			continue
		}
		score := 1 // 172.16/12: usually containers or virtual machines
		switch ip[0] {
		case 192:
			score = 3
		case 10:
			score = 2
		}
		if score > best {
			lan, best = ip.String(), score
		}
	}
	return lan, tailscale
}

// LANAddress prefers the address the owner entered over the detected one.
func (d Device) LANAddress() string {
	if s := strings.TrimSpace(d.LANIP); s != "" {
		return s
	}
	return d.DetectedLANIP
}

// TailnetAddress prefers the address the owner entered over the detected one.
func (d Device) TailnetAddress() string {
	if s := strings.TrimSpace(d.TailscaleIP); s != "" {
		return s
	}
	return d.DetectedTailscaleIP
}

// HasAddress reports whether ip belongs to the device: entered by a person,
// detected, or on one of its physical adapters.
func (d Device) HasAddress(ip net.IP) bool {
	known := []string{d.TailscaleIP, d.LANIP, d.DetectedTailscaleIP, d.DetectedLANIP}
	if d.Metrics != nil {
		for _, i := range d.Metrics.Interfaces {
			if i.Physical() {
				for _, a := range i.IPv4 {
					known = append(known, a.IP)
				}
			}
		}
	}
	return slices.ContainsFunc(known, func(s string) bool { return ip.Equal(net.ParseIP(strings.TrimSpace(s))) })
}

// Subnets lists the local networks the device's physical adapters are on.
func (d Device) Subnets() []*net.IPNet {
	if d.Metrics == nil {
		return nil
	}
	var out []*net.IPNet
	for _, i := range d.Metrics.Interfaces {
		if !i.Physical() {
			continue
		}
		for _, a := range i.IPv4 {
			ip := net.ParseIP(a.IP).To4()
			if ip == nil || !ip.IsPrivate() || a.Prefix < 8 || a.Prefix > 30 {
				continue
			}
			mask := net.CIDRMask(a.Prefix, 32)
			out = append(out, &net.IPNet{IP: ip.Mask(mask), Mask: mask})
		}
	}
	return out
}

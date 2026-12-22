package metrics

import (
	"net"
	"testing"
)

func mustMAC(t *testing.T, s string) net.HardwareAddr {
	t.Helper()
	m, err := net.ParseMAC(s)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func TestSelectPrimaryMAC(t *testing.T) {
	ip := net.ParseIP
	ethernet := nicCandidate{Index: 7, Name: "Ethernet", MAC: mustMAC(t, "a8:a1:59:00:00:01"), IPv4: []net.IP{ip("192.168.1.20").To4()}}
	hyperv := nicCandidate{Index: 2, Name: "vEthernet (Default Switch)", MAC: mustMAC(t, "00:15:5d:00:00:02"), IPv4: []net.IP{ip("172.20.0.1").To4()}}
	wifi := nicCandidate{Index: 3, Name: "Wi-Fi", MAC: mustMAC(t, "10:20:30:00:00:03"), IPv4: []net.IP{ip("192.168.1.21").To4()}}
	tailscale := nicCandidate{Index: 9, Name: "Tailscale", IPv4: []net.IP{ip("100.101.102.103").To4()}}
	randomized := nicCandidate{Index: 1, Name: "en0", MAC: mustMAC(t, "52:00:00:00:00:0b"), IPv4: []net.IP{ip("192.168.1.75").To4()}}

	tests := []struct {
		name   string
		cands  []nicCandidate
		routed net.IP
		want   string
	}{
		{"routed LAN interface wins", []nicCandidate{hyperv, wifi, ethernet}, ip("192.168.1.21").To4(), "10:20:30:00:00:03"},
		{"tailscale route falls back to wired physical NIC", []nicCandidate{hyperv, tailscale, wifi, ethernet}, ip("100.101.102.103").To4(), "A8:A1:59:00:00:01"},
		{"no route info prefers ethernet over wifi, skips hyper-v", []nicCandidate{hyperv, wifi, ethernet}, nil, "A8:A1:59:00:00:01"},
		{"routed randomized wifi MAC is still the one the LAN sees", []nicCandidate{randomized}, ip("192.168.1.75").To4(), "52:00:00:00:00:0B"},
		{"only virtual adapters yields empty", []nicCandidate{hyperv, tailscale}, nil, ""},
		{"privacy placeholder MAC is never a wake target", []nicCandidate{
			{Index: 1, Name: "en0", MAC: mustMAC(t, "02:00:00:00:00:00"), IPv4: []net.IP{ip("192.168.1.75").To4()}},
		}, ip("192.168.1.75").To4(), ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := selectPrimaryMAC(tc.cands, tc.routed); got != tc.want {
				t.Fatalf("got %q want %q", got, tc.want)
			}
		})
	}
}

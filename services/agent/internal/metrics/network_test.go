package metrics

import (
	"net"
	"reflect"
	"testing"
)

func TestClassify(t *testing.T) {
	ip := func(s string) []net.IP { return []net.IP{net.ParseIP(s).To4()} }
	for _, tc := range []struct {
		name, osKind string
		ips          []net.IP
		want         string
	}{
		{"utun6", "", ip("100.64.0.9"), KindTailscale},
		{"Tailscale", "ethernet", nil, KindTailscale},
		{"utun0", "", nil, KindVirtual},
		{"vEthernet (Default Switch)", KindEthernet, ip("172.20.0.1"), KindVirtual},
		{"docker0", "", ip("172.17.0.1"), KindVirtual},
		{"en0", KindWiFi, ip("192.168.1.75"), KindWiFi},
		{"enp5s0", "", nil, KindEthernet},
		{"Ethernet 2", "", nil, KindEthernet},
		{"WLAN", "", nil, KindWiFi},
		// An address in the CGNAT range on a real port is not Tailscale.
		{"eth0", "", ip("100.70.1.2"), KindEthernet},
	} {
		if got := classify(tc.name, tc.osKind, tc.ips); got != tc.want {
			t.Errorf("classify(%q,%q) = %q want %q", tc.name, tc.osKind, got, tc.want)
		}
	}
}

func TestWakeMACAndIPOrder(t *testing.T) {
	addr := func(ip string) []Address { return []Address{{IP: ip, Prefix: 24}} }
	ethUp := Interface{Name: "eth0", Kind: KindEthernet, MAC: "AA:00:00:00:00:01", Up: true, IPv4: addr("192.168.1.20")}
	ethDown := Interface{Name: "eth0", Kind: KindEthernet, MAC: "AA:00:00:00:00:01"}
	wifi := Interface{Name: "wlan0", Kind: KindWiFi, MAC: "BB:00:00:00:00:02", Up: true, Default: true, IPv4: addr("192.168.1.21")}
	docker := Interface{Name: "docker0", Kind: KindVirtual, MAC: "CC:00:00:00:00:03", Up: true, IPv4: addr("172.17.0.1")}
	ts := Interface{Name: "tailscale0", Kind: KindTailscale, Up: true, IPv4: addr("100.101.102.103")}

	if got := WakeMAC([]Interface{docker, ts, wifi, ethUp}); got != ethUp.MAC {
		t.Errorf("connected ethernet should win, got %s", got)
	}
	if got := WakeMAC([]Interface{ethDown, wifi}); got != wifi.MAC {
		t.Errorf("connected wifi beats an unplugged port, got %s", got)
	}
	if got := WakeMAC([]Interface{docker, ts}); got != "" {
		t.Errorf("virtual adapters are never wake targets, got %s", got)
	}
	want := []string{"192.168.1.21", "100.101.102.103"}
	if got := orderedIPs([]Interface{ts, docker, wifi}); !reflect.DeepEqual(got, want) {
		t.Errorf("orderedIPs = %v want %v", got, want)
	}
}

func TestBroadcastOf(t *testing.T) {
	if got := broadcastOf(net.ParseIP("192.168.1.75"), net.CIDRMask(24, 32)); got != "192.168.1.255" {
		t.Errorf("got %s", got)
	}
	if got := broadcastOf(net.ParseIP("10.1.2.3"), net.CIDRMask(22, 32)); got != "10.1.3.255" {
		t.Errorf("got %s", got)
	}
	if got := broadcastOf(net.ParseIP("100.1.1.1"), net.CIDRMask(32, 32)); got != "" {
		t.Errorf("point-to-point has no broadcast, got %s", got)
	}
}

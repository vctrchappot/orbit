package model

import "testing"

func TestDetectAddresses(t *testing.T) {
	// What the 0.5 agent on a Mac with Tailscale sends: sorted, tailnet first.
	lan, ts := DetectAddresses(&DeviceMetrics{IPAddresses: []string{"100.64.0.9", "172.17.0.1", "192.168.1.75"}})
	if lan != "192.168.1.75" || ts != "100.64.0.9" {
		t.Errorf("legacy: lan=%q ts=%q", lan, ts)
	}
	addr := func(ip string) []NetAddress { return []NetAddress{{IP: ip, Prefix: 24}} }
	lan, ts = DetectAddresses(&DeviceMetrics{Interfaces: []NetInterface{
		{Kind: NetVirtual, IPv4: addr("172.20.0.1")},
		{Kind: NetTailscale, IPv4: addr("100.101.102.103")},
		{Kind: NetWiFi, IPv4: addr("192.168.1.21")},
		{Kind: NetEthernet, IPv4: addr("192.168.1.20"), Default: true},
	}})
	if lan != "192.168.1.20" || ts != "100.101.102.103" {
		t.Errorf("interfaces: lan=%q ts=%q", lan, ts)
	}
	d := Device{LANIP: "10.0.0.5", DetectedLANIP: "192.168.1.2", DetectedTailscaleIP: "100.64.0.1"}
	if d.LANAddress() != "10.0.0.5" || d.TailnetAddress() != "100.64.0.1" {
		t.Error("manual values must win, detected fill the gaps")
	}
}

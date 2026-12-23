package wake

import (
	"net"
	"testing"
)

func TestAllowedTargets(t *testing.T) {
	for addr, want := range map[string]bool{
		"255.255.255.255": true, "192.168.1.255": true, "10.1.3.255": true,
		"192.168.1.20": false, "8.8.8.255": false, "::1": false, "": false,
	} {
		if got := allowed(net.ParseIP(addr)); got != want {
			t.Errorf("allowed(%q) = %v", addr, got)
		}
	}
	if len(magicPacket(make(net.HardwareAddr, 6))) != 102 {
		t.Error("magic packet must be 102 bytes")
	}
	if Send(Request{MAC: "nope"}) == nil || Send(Request{MAC: "AA:BB:CC:DD:EE:FF", Broadcasts: []string{"8.8.8.8"}}) == nil {
		t.Error("expected an error")
	}
}

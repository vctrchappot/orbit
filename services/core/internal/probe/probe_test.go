package probe

import (
	"context"
	"net"
	"testing"

	"github.com/vctr/compute-hub/services/core/internal/model"
)

func TestProbeDeviceLoopbackAndSSRFGuard(t *testing.T) {
	// Start a local TCP listener on loopback to verify TCP reachability path cleanly.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			_ = c.Close()
		}
	}()
	port := ln.Addr().(*net.TCPAddr).Port

	res := probeTarget(context.Background(), "lan", "127.0.0.1", []int{port})
	if !res.Reachable || res.LatencyMs == nil {
		t.Fatalf("expected reachable loopback target, got %+v", res)
	}

	// Public internet IP must be rejected by SSRF guard without dialing.
	blocked := probeTarget(context.Background(), "lan", "8.8.8.8", []int{443})
	if blocked.Reachable {
		t.Fatalf("expected public IP blocked, got %+v", blocked)
	}

	// Device with no IPs reports clear summary.
	empty := ProbeDevice(context.Background(), model.Device{ID: "dev_1"})
	if empty.Reachable || len(empty.Targets) != 0 {
		t.Fatalf("expected empty probe result, got %+v", empty)
	}
}

package probe

import (
	"context"
	"fmt"
	"net"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/vctr/compute-hub/services/core/internal/model"
	"github.com/vctr/compute-hub/services/core/internal/sessions"
)

type TargetResult struct {
	Kind      string   `json:"kind"` // "tailscale" | "lan"
	Address   string   `json:"address"`
	Reachable bool     `json:"reachable"`
	Method    string   `json:"method,omitempty"` // "icmp" | "tcp:22" | etc.
	LatencyMs *float64 `json:"latency_ms,omitempty"`
	Detail    string   `json:"detail"`
}

type DeviceProbe struct {
	DeviceID  string         `json:"device_id"`
	Reachable bool           `json:"reachable"`
	Summary   string         `json:"summary"`
	Targets   []TargetResult `json:"targets"`
	CheckedAt time.Time      `json:"checked_at"`
}

// ProbeDevice checks real network reachability on a device's Tailscale IP and LAN IP.
// It strictly rejects non-private/non-tailnet IPs and never alters the device's agent online status.
func ProbeDevice(ctx context.Context, dev model.Device) DeviceProbe {
	now := time.Now().UTC()
	out := DeviceProbe{
		DeviceID:  dev.ID,
		Targets:   []TargetResult{},
		CheckedAt: now,
	}

	type targetSpec struct {
		kind string
		addr string
	}
	var specs []targetSpec
	tsIP := strings.TrimSpace(dev.TailscaleIP)
	lanIP := strings.TrimSpace(dev.LANIP)
	if lanIP == "" && dev.Metrics != nil && len(dev.Metrics.IPAddresses) > 0 {
		lanIP = strings.TrimSpace(dev.Metrics.IPAddresses[0])
	}
	if tsIP != "" {
		specs = append(specs, targetSpec{kind: "tailscale", addr: tsIP})
	}
	if lanIP != "" && lanIP != tsIP {
		specs = append(specs, targetSpec{kind: "lan", addr: lanIP})
	}

	if len(specs) == 0 {
		out.Summary = "No Tailscale or LAN IP configured"
		return out
	}

	ports := probePortsForOS(dev.OS)
	results := make([]TargetResult, len(specs))
	var wg sync.WaitGroup
	for i, sp := range specs {
		wg.Add(1)
		go func(idx int, s targetSpec) {
			defer wg.Done()
			results[idx] = probeTarget(ctx, s.kind, s.addr, ports)
		}(i, sp)
	}
	wg.Wait()

	out.Targets = results
	var hitLabels []string
	for _, r := range results {
		if r.Reachable {
			out.Reachable = true
			if r.LatencyMs != nil {
				hitLabels = append(hitLabels, fmt.Sprintf("%s (%.1f ms via %s)", r.Kind, *r.LatencyMs, r.Method))
			} else {
				hitLabels = append(hitLabels, fmt.Sprintf("%s (%s)", r.Kind, r.Method))
			}
		}
	}
	if out.Reachable {
		out.Summary = "Reachable on " + strings.Join(hitLabels, ", ")
	} else {
		out.Summary = "No response on configured Tailscale/LAN addresses"
	}
	return out
}

func probePortsForOS(osName string) []int {
	switch strings.ToLower(osName) {
	case "darwin":
		return []int{22, 5900, 11434}
	case "windows":
		return []int{3389, 22, 11434}
	default:
		return []int{22, 11434}
	}
}

func probeTarget(ctx context.Context, kind, addr string, ports []int) TargetResult {
	res := TargetResult{Kind: kind, Address: addr}
	ip, err := sessions.ValidatePrivateHost(addr)
	if err != nil {
		res.Detail = "Skipped: address is not a private LAN or Tailscale IP"
		return res
	}
	ipStr := ip.String()

	// 1. Try TCP dial first on known local ports (fast, reliable even when ICMP is filtered).
	for _, port := range ports {
		start := time.Now()
		d := net.Dialer{Timeout: 600 * time.Millisecond}
		conn, err := d.DialContext(ctx, "tcp", net.JoinHostPort(ipStr, fmt.Sprintf("%d", port)))
		if err == nil {
			_ = conn.Close()
			ms := round1(float64(time.Since(start).Microseconds()) / 1000.0)
			res.Reachable = true
			res.Method = fmt.Sprintf("tcp:%d", port)
			res.LatencyMs = &ms
			res.Detail = fmt.Sprintf("TCP port %d accepted connection", port)
			return res
		}
	}

	// 2. Fallback to unprivileged OS ping (single packet, short timeout).
	if ok, ms := pingHost(ctx, ipStr); ok {
		res.Reachable = true
		res.Method = "icmp"
		res.LatencyMs = &ms
		res.Detail = "Responded to ICMP echo"
		return res
	}

	res.Detail = "Unreachable (no ICMP echo or open SSH/RDP/VNC port)"
	return res
}

func pingHost(ctx context.Context, ip string) (bool, float64) {
	pCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()

	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.CommandContext(pCtx, "ping", "-c", "1", "-W", "1200", ip)
	case "windows":
		cmd = exec.CommandContext(pCtx, "ping", "-n", "1", "-w", "1200", ip)
	default:
		cmd = exec.CommandContext(pCtx, "ping", "-c", "1", "-W", "2", ip)
	}
	start := time.Now()
	if err := cmd.Run(); err != nil {
		return false, 0
	}
	return true, round1(float64(time.Since(start).Microseconds()) / 1000.0)
}

func round1(v float64) float64 {
	return float64(int(v*10+0.5)) / 10.0
}

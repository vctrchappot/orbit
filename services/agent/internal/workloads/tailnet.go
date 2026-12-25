package workloads

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/vctr/compute-hub/services/agent/internal/sysexec"
)

// Tailnet opens workload ports with "tailscale serve". That is reachable from
// the tailnet only, never from the home network or the internet. It touches no
// entry that does not lead to the port range of workloads.
type Tailnet struct {
	// Run executes one program; tests replace it.
	Run func(ctx context.Context, timeout time.Duration, program string, args ...string) (string, error)
}

func NewTailnet() Tailnet { return Tailnet{Run: sysexec.Output} }

func (t Tailnet) tailscale(ctx context.Context, args ...string) (string, error) {
	program, ok := sysexec.FindExe("tailscale")
	if !ok {
		program = "tailscale"
	}
	return t.Run(ctx, 20*time.Second, program, args...)
}

// Sync opens exactly these ports and closes all others that lead to workloads.
func (t Tailnet) Sync(ctx context.Context, ways []Access) (host string, results []PortResult, err error) {
	results = []PortResult{}
	raw, err := t.tailscale(ctx, "status", "--json")
	if err != nil {
		return "", results, errors.New("Tailscale did not answer: " + err.Error())
	}
	var status struct {
		BackendState string
		Self         struct{ DNSName string }
	}
	if json.Unmarshal([]byte(raw), &status) != nil || status.BackendState != "Running" {
		return "", results, errors.New("Tailscale is not connected on this device")
	}
	host = strings.TrimSuffix(status.Self.DNSName, ".")
	raw, err = t.tailscale(ctx, "serve", "status", "--json")
	if err != nil {
		return host, results, errors.New("Tailscale did not list its open ports: " + err.Error())
	}
	open, err := servedPorts(raw)
	if err != nil {
		return host, results, err
	}
	wanted := map[int]int{}
	for _, w := range ways {
		wanted[w.Port] = w.Host
	}
	for _, port := range slices.Sorted(maps.Keys(open)) {
		if open[port] == 0 || wanted[port] == open[port] {
			continue
		}
		if _, offErr := t.tailscale(ctx, "serve", "--tcp="+strconv.Itoa(port), "off"); offErr != nil {
			err = errors.Join(err, fmt.Errorf("port %d could not be closed: %w", port, offErr))
			continue
		}
		delete(open, port)
	}
	for _, w := range ways {
		results = append(results, PortResult{Port: w.Port, Error: t.open(ctx, w, open)})
	}
	return host, results, err
}

func (t Tailnet) open(ctx context.Context, w Access, open map[int]int) string {
	if !between(w.Host, PortMin, PortMax) || !between(w.Port, 1024, 65535) {
		return "This port is not allowed for workloads"
	}
	if target, used := open[w.Port]; used {
		if target == w.Host {
			return ""
		}
		return fmt.Sprintf("Port %d is already used by another Tailscale service on this device", w.Port)
	}
	if _, err := t.tailscale(ctx, "serve", "--bg", "--tcp="+strconv.Itoa(w.Port), "tcp://127.0.0.1:"+strconv.Itoa(w.Host)); err != nil {
		return "Tailscale did not open the port: " + err.Error()
	}
	return ""
}

// servedPorts lists what Tailscale serves: the loopback port for entries of
// workloads, 0 for everything else.
func servedPorts(raw string) (map[int]int, error) {
	var v struct {
		TCP map[string]struct {
			TCPForward    string
			TerminateTLS  string
			HTTP, HTTPS   bool
			ProxyProtocol int
		}
	}
	if strings.TrimSpace(raw) != "" {
		if err := json.Unmarshal([]byte(raw), &v); err != nil {
			return nil, errors.New("Tailscale's list of open ports was not readable")
		}
	}
	out := map[int]int{}
	for key, entry := range v.TCP {
		port, err := strconv.Atoi(key)
		if err != nil {
			continue
		}
		out[port] = 0
		host, target, err := net.SplitHostPort(entry.TCPForward)
		if n, convErr := strconv.Atoi(target); err == nil && convErr == nil && host == "127.0.0.1" && between(n, PortMin, PortMax) {
			out[port] = n
		}
	}
	return out, nil
}

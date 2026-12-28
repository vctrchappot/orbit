package workloads

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/vctr/compute-hub/services/agent/internal/sysexec"
)

// Tailnet opens workload ports: TCP with "tailscale serve", UDP with Relay. Both
// are reachable from the tailnet only, never from the home network or the internet. It touches no
// entry that does not lead to the port range of workloads.
type Tailnet struct {
	// Run executes one program; tests replace it.
	Run func(ctx context.Context, timeout time.Duration, program string, args ...string) (string, error)
	// UDP is nil where there is nobody to keep such ports open, as in the setup
	// commands.
	UDP *Relay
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
	host, addrs, err := self(raw)
	if err != nil {
		return "", results, err
	}
	var udp []Access
	for _, w := range ways {
		if w.Protocol == UDP {
			udp = append(udp, w)
		}
	}
	ways = slices.DeleteFunc(slices.Clone(ways), func(w Access) bool { return w.Protocol == UDP })
	if t.UDP != nil {
		results = append(results, t.UDP.Set(addrs, udp)...)
	}
	raw, err = t.tailscale(ctx, "serve", "status", "--json")
	if err != nil {
		return host, results, errors.New("Tailscale did not list its open ports: " + err.Error())
	}
	open, err := servedPorts(raw)
	if err != nil {
		return host, results, err
	}
	wanted := map[int]served{}
	for _, w := range ways {
		wanted[w.Port] = served{w.Host, w.Web}
	}
	for _, port := range slices.Sorted(maps.Keys(open)) {
		if open[port].host == 0 || wanted[port] == open[port] {
			continue
		}
		if _, offErr := t.tailscale(ctx, "serve", open[port].flag()+strconv.Itoa(port), "off"); offErr != nil {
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

// self reads the name and the addresses of this device from "tailscale status".
func self(raw string) (host string, addrs []netip.Addr, err error) {
	var status struct {
		BackendState string
		Self         struct {
			DNSName      string
			TailscaleIPs []netip.Addr
		}
	}
	if json.Unmarshal([]byte(raw), &status) != nil || status.BackendState != "Running" {
		return "", nil, errors.New("Tailscale is not connected on this device")
	}
	return strings.TrimSuffix(status.Self.DNSName, "."), status.Self.TailscaleIPs, nil
}

// Addresses are those of this device on the tailnet.
func (t Tailnet) Addresses(ctx context.Context) ([]netip.Addr, error) {
	raw, err := t.tailscale(ctx, "status", "--json")
	if err != nil {
		return nil, err
	}
	_, addrs, err := self(raw)
	return addrs, err
}

func (t Tailnet) open(ctx context.Context, w Access, open map[int]served) string {
	if !between(w.Host, PortMin, PortMax) || !between(w.Port, 1024, 65535) {
		return "This port is not allowed for workloads"
	}
	if target, used := open[w.Port]; used {
		if target == (served{w.Host, w.Web}) {
			return ""
		}
		return fmt.Sprintf("Port %d is already used by another Tailscale service on this device", w.Port)
	}
	scheme := "tcp"
	if w.Web {
		scheme = "http"
	}
	if _, err := t.tailscale(ctx, "serve", "--bg", served{web: w.Web}.flag()+strconv.Itoa(w.Port), scheme+"://127.0.0.1:"+strconv.Itoa(w.Host)); err != nil {
		return "Tailscale did not open the port: " + err.Error()
	}
	return ""
}

// served is one open port: the loopback port behind it, or 0 when it has
// nothing to do with workloads.
type served struct {
	host int
	web  bool
}

func (s served) flag() string {
	if s.web {
		return "--https="
	}
	return "--tcp="
}

func workloadPort(address string) int {
	host, port, err := net.SplitHostPort(address)
	n, convErr := strconv.Atoi(port)
	if err != nil || convErr != nil || host != "127.0.0.1" || !between(n, PortMin, PortMax) {
		return 0
	}
	return n
}

// servedPorts lists what Tailscale serves.
func servedPorts(raw string) (map[int]served, error) {
	var v struct {
		TCP map[string]struct{ TCPForward string }
		Web map[string]struct {
			Handlers map[string]struct{ Proxy string }
		}
	}
	if strings.TrimSpace(raw) != "" {
		if err := json.Unmarshal([]byte(raw), &v); err != nil {
			return nil, errors.New("Tailscale's list of open ports was not readable")
		}
	}
	out := map[int]served{}
	for key, entry := range v.TCP {
		if port, err := strconv.Atoi(key); err == nil {
			out[port] = served{host: workloadPort(entry.TCPForward)}
		}
	}
	for key, site := range v.Web {
		_, number, _ := net.SplitHostPort(key)
		port, err := strconv.Atoi(number)
		// Anything with more than the one entry that Orbit makes is not its own.
		if root := site.Handlers["/"]; err == nil && len(site.Handlers) == 1 {
			if address, ok := strings.CutPrefix(root.Proxy, "http://"); ok {
				out[port] = served{workloadPort(address), true}
			}
		}
	}
	return out, nil
}

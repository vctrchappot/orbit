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
// are reachable from the tailnet only. What may be reached from further away is up to
// Home, or to Tailscale Funnel for web pages. It touches no entry that does not lead
// to the port range of workloads.
type Tailnet struct {
	// Run executes one program; tests replace it.
	Run func(ctx context.Context, timeout time.Duration, program string, args ...string) (string, error)
	// UDP is nil where there is nobody to keep such ports open, as in the setup
	// commands.
	UDP *Relay
	// Home is nil there too: then nothing is open beyond the tailnet.
	Home *Home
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
func (t Tailnet) Sync(ctx context.Context, ways []Access) (out OpenPorts, err error) {
	// The home network does not depend on Tailscale.
	outside := map[Door]string{}
	if t.Home != nil {
		var further []Access
		for _, w := range ways {
			if w.Reach != "" && !funnelled(w) {
				further = append(further, w)
			}
		}
		var addrs []netip.Addr
		addrs, outside = t.Home.Sync(ctx, further)
		if len(further) > 0 {
			for _, a := range addrs {
				out.Home = append(out.Home, a.String())
			}
		}
	}
	host, results, err := t.sync(ctx, ways, outside)
	out.Host, out.Ports = host, results
	answered := map[Door]bool{}
	for i := range out.Ports {
		answered[out.Ports[i].Door()] = true
	}
	for _, w := range ways { // Tailscale may be away while the home network works
		if w.Reach != "" && !answered[w.Door()] {
			out.Ports = append(out.Ports, PortResult{Port: w.Port, Protocol: w.Protocol, Error: "Tailscale did not open the port"})
		}
	}
	for i := range out.Ports {
		p := &out.Ports[i]
		for _, w := range ways {
			if w.Door() == p.Door() && w.Reach != "" {
				p.Reach = w.Reach
				problem, known := outside[w.Door()]
				if p.Outside = problem; !known {
					p.Outside = "This agent opens ports to the tailnet only"
				}
			}
		}
	}
	return out, err
}

// funnelled are web pages for everybody: Tailscale gives them HTTPS with a real
// certificate and needs no open port in the router.
func funnelled(w Access) bool { return w.Web && w.Reach == ReachPublic }

// funnel says why Tailscale cannot open the page to everybody, or nothing.
func (t Tailnet) funnel(w Access, able bool) string {
	switch {
	case t.Home == nil || !ReachAllowed(t.Home.Allowed, w.Reach):
		return refusedReach + w.Reach
	case !slices.Contains(FunnelPorts, w.Port):
		return "Tailscale opens web pages to the internet only on the ports 8443 and 10000"
	case !able:
		return "Tailscale Funnel is not allowed for this device. Allow it in the access controls of Tailscale (node attribute \"funnel\") and turn on HTTPS certificates"
	}
	return ""
}

// sync does the part of Tailscale. It notes in outside how opening pages to everybody went.
func (t Tailnet) sync(ctx context.Context, ways []Access, outside map[Door]string) (host string, results []PortResult, err error) {
	results = []PortResult{}
	raw, err := t.tailscale(ctx, "status", "--json")
	if err != nil {
		return "", results, errors.New("Tailscale did not answer: " + err.Error())
	}
	host, addrs, err := self(raw)
	if err != nil {
		return "", results, err
	}
	able := canFunnel(raw)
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
	for i, w := range ways {
		if funnelled(w) {
			if outside[w.Door()] = t.funnel(w, able); outside[w.Door()] != "" {
				ways[i].Reach = "" // the tailnet still gets it
			}
		}
		wanted[w.Port] = target(ways[i])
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
		problem := t.open(ctx, w, open)
		if funnelled(w) && problem != "" {
			outside[w.Door()] = problem
		}
		results = append(results, PortResult{Port: w.Port, Error: problem})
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

// canFunnel reads whether the tailnet lets this device open pages to everybody.
func canFunnel(raw string) bool {
	var status struct {
		Self struct{ CapMap map[string]any }
	}
	if json.Unmarshal([]byte(raw), &status) != nil {
		return false
	}
	_, able := status.Self.CapMap["funnel"]
	return able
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
	if there, used := open[w.Port]; used {
		if there == target(w) {
			return ""
		}
		return fmt.Sprintf("Port %d is already used by another Tailscale service on this device", w.Port)
	}
	scheme := "tcp"
	if w.Web {
		scheme = "http"
	}
	verb := "serve"
	if funnelled(w) {
		verb = "funnel"
	}
	if _, err := t.tailscale(ctx, verb, "--bg", target(w).flag()+strconv.Itoa(w.Port), scheme+"://127.0.0.1:"+strconv.Itoa(w.Host)); err != nil {
		return "Tailscale did not open the port: " + err.Error()
	}
	return ""
}

// served is one open port: the loopback port behind it, or 0 when it has
// nothing to do with workloads.
type served struct {
	host   int
	web    bool
	public bool // Funnel is on
}

func target(w Access) served { return served{w.Host, w.Web, funnelled(w)} }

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
		AllowFunnel map[string]bool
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
				out[port] = served{host: workloadPort(address), web: true}
			}
		}
	}
	for key, on := range v.AllowFunnel {
		_, number, _ := net.SplitHostPort(key)
		if port, err := strconv.Atoi(number); err == nil && on {
			s := out[port]
			s.public = true
			out[port] = s
		}
	}
	return out, nil
}

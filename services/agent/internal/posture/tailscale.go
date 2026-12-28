package posture

import (
	"cmp"
	"context"
	"encoding/json"
	"slices"
	"strings"
	"time"
)

type Tailscale struct {
	Installed bool       `json:"installed"`
	State     string     `json:"state,omitempty"` // Running, Stopped, NeedsLogin …
	Version   string     `json:"version,omitempty"`
	Name      string     `json:"name,omitempty"`
	KeyExpiry *time.Time `json:"key_expiry,omitempty"`
	Peers     []Peer     `json:"peers"`
	// Served are ports that other devices in the tailnet can reach through
	// Tailscale Serve or, for UDP, through this agent; Funnel are those the whole internet can.
	Served []string `json:"served"`
	Funnel []string `json:"funnel"`
	SSH    *bool    `json:"ssh,omitempty"` // Tailscale SSH
	Health []string `json:"health"`
}

type Peer struct {
	Name   string `json:"name"`
	OS     string `json:"os"`
	Online bool   `json:"online"`
	// Path is direct, relayed or empty when there is no connection now.
	Path string `json:"path,omitempty"`
}

func parseTailscale(raw string) (*Tailscale, error) {
	type node struct {
		HostName, DNSName, OS, CurAddr, Relay string
		Online, Active, ExitNode              bool
		KeyExpiry                             *time.Time
	}
	var v struct {
		Version, BackendState string
		Self                  *node
		Peer                  map[string]node
		Health                []string
	}
	if err := json.Unmarshal([]byte(raw), &v); err != nil {
		return nil, err
	}
	name := func(n node) string {
		first, _, _ := strings.Cut(n.DNSName, ".")
		return cmp.Or(first, n.HostName)
	}
	version, _, _ := strings.Cut(v.Version, "-")
	t := &Tailscale{Installed: true, State: v.BackendState, Version: version, Peers: []Peer{}, Served: []string{}, Funnel: []string{}, Health: v.Health}
	if t.Health == nil {
		t.Health = []string{}
	}
	if v.Self != nil {
		t.Name, t.KeyExpiry = name(*v.Self), v.Self.KeyExpiry
	}
	for _, p := range v.Peer {
		peer := Peer{Name: name(p), OS: p.OS, Online: p.Online}
		if p.Active && p.CurAddr != "" {
			peer.Path = "direct"
		} else if p.Active && p.Relay != "" {
			peer.Path = "relayed"
		}
		t.Peers = append(t.Peers, peer)
	}
	slices.SortFunc(t.Peers, func(a, b Peer) int {
		if a.Online != b.Online {
			if a.Online {
				return -1
			}
			return 1
		}
		return cmp.Compare(a.Name, b.Name)
	})
	t.Peers = t.Peers[:min(len(t.Peers), 100)]
	return t, nil
}

// parseServe reads "tailscale serve status --json".
func parseServe(raw string) (served, funnel []string) {
	served, funnel = []string{}, []string{}
	var v struct {
		TCP map[string]struct{ TCPForward string }
		Web map[string]struct {
			Handlers map[string]struct{ Proxy, Path, Text string }
		}
		AllowFunnel map[string]bool
	}
	if json.Unmarshal([]byte(raw), &v) != nil {
		return
	}
	port := func(hostPort string) string { return hostPort[strings.LastIndex(hostPort, ":")+1:] }
	target := map[string]string{}
	for p, h := range v.TCP {
		target[p] = h.TCPForward
	}
	for hp, w := range v.Web {
		for at, h := range w.Handlers {
			if at == "/" || target[port(hp)] == "" {
				target[port(hp)] = cmp.Or(h.Proxy, h.Path, "text")
			}
		}
	}
	open := map[string]bool{}
	for hp, on := range v.AllowFunnel {
		open[port(hp)] = open[port(hp)] || on
	}
	for p, to := range target {
		entry := p
		if to != "" {
			entry += " → " + to
		}
		if open[p] {
			funnel = append(funnel, entry)
		} else {
			served = append(served, entry)
		}
	}
	slices.Sort(served)
	slices.Sort(funnel)
	return
}

func (c *Collector) tailscale(ctx context.Context) (*Tailscale, error) {
	bin := ""
	for _, p := range []string{"/usr/bin/tailscale", "/usr/sbin/tailscale", "/opt/homebrew/bin/tailscale", "/usr/local/bin/tailscale", "/Applications/Tailscale.app/Contents/MacOS/Tailscale", `C:\Program Files\Tailscale\tailscale.exe`} {
		if c.Sys.Exists(p) {
			bin = p
			break
		}
	}
	if bin == "" {
		return &Tailscale{Peers: []Peer{}, Served: []string{}, Funnel: []string{}, Health: []string{}}, nil
	}
	out, err := c.Sys.Run(ctx, bin, "status", "--json")
	if err != nil && out == "" {
		return nil, errUnknown("Tailscale is installed but does not answer.")
	}
	t, err := parseTailscale(out)
	if err != nil {
		return nil, errUnknown("Tailscale is installed but does not answer.")
	}
	if out, err := c.Sys.Run(ctx, bin, "serve", "status", "--json"); err == nil {
		t.Served, t.Funnel = parseServe(out)
	}
	if c.Relayed != nil {
		t.Served = append(t.Served, c.Relayed()...)
	}
	if out, err := c.Sys.Run(ctx, bin, "debug", "prefs"); err == nil {
		var prefs struct{ RunSSH *bool }
		if json.Unmarshal([]byte(out), &prefs) == nil {
			t.SSH = prefs.RunSSH
		}
	}
	return t, nil
}

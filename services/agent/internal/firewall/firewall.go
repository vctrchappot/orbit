// Package firewall reads the firewall of a machine and, with the rights of the
// helper, changes it. Only rules marked as Orbit's are ever added or removed.
package firewall

import (
	"context"
	"fmt"
	"net/netip"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/vctr/compute-hub/services/agent/internal/host"
)

// Rule lets inbound traffic to a port range in, or keeps it out.
type Rule struct {
	ID        string `json:"id"`
	Action    string `json:"action"`             // allow or deny
	Protocol  string `json:"protocol"`           // tcp or udp
	Port      int    `json:"port"`               // first port
	PortEnd   int    `json:"port_end,omitempty"` // last port of a range
	Source    string `json:"source,omitempty"`   // CIDR, empty for everywhere
	Interface string `json:"interface,omitempty"`
	Label     string `json:"label,omitempty"`
}

// Settings are the wanted changes. Rules, when set, is the full list of Orbit's rules.
type Settings struct {
	Enabled        *bool   `json:"enabled,omitempty"`
	DefaultInbound string  `json:"default_inbound,omitempty"` // deny or allow
	Stealth        *bool   `json:"stealth,omitempty"`
	Rules          *[]Rule `json:"rules,omitempty"`
}

// State is what a firewall does now.
type State struct {
	Engine         string `json:"engine"` // ufw, firewalld, macos, windows, or empty
	Enabled        *bool  `json:"enabled,omitempty"`
	DefaultInbound string `json:"default_inbound,omitempty"`
	Stealth        *bool  `json:"stealth,omitempty"`
	Rules          []Rule `json:"rules"`
	// Foreign are rules made elsewhere, as the firewall prints them.
	Foreign []string `json:"foreign"`
	// Complete says whether rules could be read; without the helper often not.
	Complete bool `json:"complete"`
	// Features lists what this engine can change: enable, default, rules,
	// interface (with adapter_names on Windows), stealth.
	Features []string `json:"features"`
	Note     string   `json:"note,omitempty"`
}

// Engine is one kind of firewall.
type Engine interface {
	Name() string
	Features() []string
	// Read may run without rights and then reports less.
	Read(ctx context.Context) State
	// Apply makes the changes. known are Orbit's rules from the last change.
	Apply(ctx context.Context, want Settings, known []Rule) error
	Backup(ctx context.Context, dir string) error
	Restore(ctx context.Context, dir string) error
}

// Detect returns the firewall of this machine, or nil.
func Detect(sys host.System) Engine {
	switch sys.OS() {
	case "linux":
		switch {
		case sys.Exists("/usr/bin/firewall-cmd") && !sys.Exists("/usr/sbin/ufw"):
			return firewalld{sys}
		case sys.Exists("/usr/sbin/ufw"):
			return ufw{sys}
		}
	case "darwin":
		return macOS{sys}
	case "windows":
		return windows{sys}
	}
	return nil
}

var (
	idRE        = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,39}$`)
	interfaceRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9 _.()*-]{0,63}$`)
	labelRE     = regexp.MustCompile(`^[^\x00-\x1f'"$;|&<>\x60\\]{0,60}$`)
)

func (r Rule) Validate() error {
	switch {
	case !idRE.MatchString(r.ID):
		return fmt.Errorf("invalid rule id %q", r.ID)
	case r.Action != "allow" && r.Action != "deny":
		return fmt.Errorf("rule %s: action must be allow or deny", r.ID)
	case r.Protocol != "tcp" && r.Protocol != "udp":
		return fmt.Errorf("rule %s: protocol must be tcp or udp", r.ID)
	case r.Port < 1 || r.Port > 65535 || (r.PortEnd != 0 && (r.PortEnd < r.Port || r.PortEnd > 65535)):
		return fmt.Errorf("rule %s: invalid port", r.ID)
	case r.Interface != "" && !interfaceRE.MatchString(r.Interface):
		return fmt.Errorf("rule %s: invalid interface", r.ID)
	case !labelRE.MatchString(r.Label):
		return fmt.Errorf("rule %s: invalid label", r.ID)
	}
	if r.Source != "" {
		p, err := netip.ParsePrefix(r.Source)
		if err != nil || p != p.Masked() {
			return fmt.Errorf("rule %s: source must be a network such as 192.168.1.0/24", r.ID)
		}
	}
	return nil
}

// onTailscale reports whether only the tailnet can use the rule. No other
// adapter says who is behind it.
func (r Rule) onTailscale() bool {
	return strings.EqualFold(r.Interface, "tailscale0") || strings.EqualFold(r.Interface, "Tailscale")
}

// Public reports whether a rule may let the whole world in.
func (r Rule) Public() bool {
	if r.Action != "allow" || r.onTailscale() {
		return false
	}
	if r.Source == "" {
		return true
	}
	p, err := netip.ParsePrefix(r.Source)
	return err != nil || !privateNetwork(p)
}

var private = []netip.Prefix{
	netip.MustParsePrefix("10.0.0.0/8"), netip.MustParsePrefix("172.16.0.0/12"), netip.MustParsePrefix("192.168.0.0/16"),
	netip.MustParsePrefix("100.64.0.0/10"), netip.MustParsePrefix("127.0.0.0/8"), netip.MustParsePrefix("169.254.0.0/16"),
	netip.MustParsePrefix("fc00::/7"), netip.MustParsePrefix("fe80::/10"), netip.MustParsePrefix("::1/128"),
}

func privateNetwork(p netip.Prefix) bool {
	return slices.ContainsFunc(private, func(n netip.Prefix) bool { return n.Contains(p.Addr()) && p.Bits() >= n.Bits() })
}

func (r Rule) covers(port int, protocol string) bool {
	return r.Protocol == protocol && port >= r.Port && port <= max(r.Port, r.PortEnd)
}

func (r Rule) ports(sep string) string {
	if r.PortEnd > r.Port {
		return strconv.Itoa(r.Port) + sep + strconv.Itoa(r.PortEnd)
	}
	return strconv.Itoa(r.Port)
}

// Validate checks the wanted settings against what the engine can do.
func (s Settings) Validate(features []string) error {
	need := func(feature string) error {
		if !slices.Contains(features, feature) {
			return fmt.Errorf("this firewall cannot be changed that way (%s)", feature)
		}
		return nil
	}
	if s.Enabled != nil {
		if err := need("enable"); err != nil {
			return err
		}
	}
	if s.Stealth != nil {
		if err := need("stealth"); err != nil {
			return err
		}
	}
	if s.DefaultInbound != "" {
		if s.DefaultInbound != "deny" && s.DefaultInbound != "allow" {
			return fmt.Errorf("default_inbound must be deny or allow")
		}
		if err := need("default"); err != nil {
			return err
		}
	}
	if s.Rules == nil {
		return nil
	}
	if err := need("rules"); err != nil {
		return err
	}
	if len(*s.Rules) > 100 {
		return fmt.Errorf("at most 100 rules are allowed")
	}
	seen := map[string]bool{}
	for _, r := range *s.Rules {
		if err := r.Validate(); err != nil {
			return err
		}
		if seen[r.ID] {
			return fmt.Errorf("rule %s appears twice", r.ID)
		}
		seen[r.ID] = true
		if r.Interface != "" {
			if err := need("interface"); err != nil {
				return err
			}
			// Only Windows has adapters with spaces in their names.
			if strings.ContainsAny(r.Interface, " ()*") && !slices.Contains(features, "adapter_names") {
				return fmt.Errorf("rule %s: invalid interface", r.ID)
			}
		}
	}
	return nil
}

func (s Settings) Empty() bool {
	return s.Enabled == nil && s.DefaultInbound == "" && s.Stealth == nil && s.Rules == nil
}

// After predicts the state once want is applied.
func (st State) After(want Settings) State {
	if want.Enabled != nil {
		st.Enabled = want.Enabled
	}
	if want.DefaultInbound != "" {
		st.DefaultInbound = want.DefaultInbound
	}
	if want.Stealth != nil {
		st.Stealth = want.Stealth
	}
	if want.Rules != nil {
		st.Rules = *want.Rules
	}
	return st
}

var tailnet = netip.MustParsePrefix("100.64.0.0/10")

// shuts reports whether a rule keeps everybody, or the Tailscale network, out of
// a port. Block rules win on every firewall Orbit knows.
func (r Rule) shuts(port int) bool {
	if r.Action != "deny" || !r.covers(port, "tcp") {
		return false
	}
	if r.Interface != "" && !strings.HasPrefix(strings.ToLower(r.Interface), "tailscale") {
		return false
	}
	if r.Source == "" {
		return true
	}
	p, err := netip.ParsePrefix(r.Source)
	return err != nil || p.Overlaps(tailnet)
}

// Admits reports whether TCP connections from outside can reach a port.
func (st State) Admits(port int) bool {
	if st.Enabled == nil || !*st.Enabled || st.Engine == "macos" {
		return true
	}
	if slices.ContainsFunc(st.Rules, func(r Rule) bool { return r.shuts(port) }) {
		return false
	}
	if st.DefaultInbound == "allow" {
		return true
	}
	if slices.ContainsFunc(st.Rules, func(r Rule) bool { return r.Action == "allow" && r.covers(port, "tcp") }) {
		return true
	}
	return slices.ContainsFunc(st.Foreign, func(line string) bool { return foreignAdmits(line, port) })
}

var portRE = regexp.MustCompile(`\b(\d{1,5})(?:[:-](\d{1,5}))?\b`)

// foreignAdmits looks for a port in a rule printed by the firewall itself.
func foreignAdmits(line string, port int) bool {
	low := strings.ToLower(line)
	if !strings.Contains(low, "allow") && !strings.Contains(low, "accept") && !strings.Contains(low, "limit") && !strings.Contains(low, "service") {
		return false
	}
	if port == 22 && (strings.Contains(low, "openssh") || strings.Contains(low, "ssh")) {
		return true
	}
	// Addresses contain numbers too; look only behind "port" or before "/tcp".
	for _, field := range strings.Fields(low) {
		if strings.Contains(field, ".") || (strings.Contains(field, "/") && !strings.HasSuffix(field, "/tcp")) {
			continue
		}
		m := portRE.FindStringSubmatch(strings.TrimSuffix(field, "/tcp"))
		if m == nil || m[0] != strings.TrimSuffix(field, "/tcp") {
			continue
		}
		first, _ := strconv.Atoi(m[1])
		last := first
		if m[2] != "" {
			last, _ = strconv.Atoi(m[2])
		}
		if port >= first && port <= last {
			return true
		}
	}
	return false
}

func ptr[T any](v T) *T { return &v }

// sameRule compares what the firewall would do, not names.
func sameRule(a, b Rule) bool {
	a.Label, b.Label = "", ""
	return a == b
}

// changes splits the difference between two rule lists.
func changes(known, want []Rule) (remove, add []Rule) {
	for _, k := range known {
		if !slices.ContainsFunc(want, func(w Rule) bool { return sameRule(k, w) }) {
			remove = append(remove, k)
		}
	}
	for _, w := range want {
		if !slices.ContainsFunc(known, func(k Rule) bool { return sameRule(k, w) }) {
			add = append(add, w)
		}
	}
	return remove, add
}

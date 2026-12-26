package security

import (
	"errors"
	"fmt"
	"net/netip"
	"regexp"
	"slices"
	"strings"
	"time"
)

// Policy is a reusable profile. Only what is set is compared and applied.
type Policy struct {
	ID          string    `json:"id"`
	Name        string    `json:"name"`
	Description string    `json:"description"`
	BuiltIn     bool      `json:"built_in"`
	Settings    Change    `json:"settings"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
	DeviceIDs   []string  `json:"device_ids"`
}

// BuiltIn profiles cannot be changed, only copied.
func BuiltIn() []Policy {
	return []Policy{
		{ID: "baseline", BuiltIn: true, Name: "Baseline", Description: "A sensible minimum for every device.",
			Settings: Change{
				SSH:      &SSHSettings{PasswordAuth: ptr(false), PubkeyAuth: ptr(true), RootLogin: ptr("prohibit-password")},
				Firewall: &FirewallSettings{Enabled: ptr(true)},
			}},
		{ID: "strict", BuiltIn: true, Name: "Strict", Description: "For servers and devices that leave the house.",
			Settings: Change{
				SSH:      &SSHSettings{PasswordAuth: ptr(false), PubkeyAuth: ptr(true), RootLogin: ptr("no"), MaxAuthTries: ptr(3), X11Forwarding: ptr(false)},
				Firewall: &FirewallSettings{Enabled: ptr(true), DefaultInbound: "deny", Stealth: ptr(true)},
			}},
	}
}

var userRE = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9._-]{0,63}$`)

// Validate is the server's own check. The helper checks everything again.
func (c Change) Validate() error {
	if c.Empty() {
		return errors.New("the change is empty")
	}
	if s := c.SSH; s != nil {
		if s.RootLogin != nil && !slices.Contains([]string{"no", "prohibit-password", "yes"}, *s.RootLogin) {
			return errors.New("root_login must be no, prohibit-password or yes")
		}
		if s.Ports != nil && (len(s.Ports) == 0 || len(s.Ports) > 4) {
			return errors.New("give one to four SSH ports")
		}
		for _, p := range s.Ports {
			if p < 1 || p > 65535 {
				return fmt.Errorf("invalid port %d", p)
			}
		}
		if s.AllowUsers != nil {
			for _, u := range *s.AllowUsers {
				if !userRE.MatchString(u) {
					return fmt.Errorf("invalid user name %q", u)
				}
			}
		}
		if s.MaxAuthTries != nil && (*s.MaxAuthTries < 1 || *s.MaxAuthTries > 20) {
			return errors.New("max_auth_tries must be between 1 and 20")
		}
		if s.PasswordAuth != nil && s.PubkeyAuth != nil && !*s.PasswordAuth && !*s.PubkeyAuth {
			return errors.New("password and key login cannot both be off")
		}
	}
	if f := c.Firewall; f != nil {
		if f.DefaultInbound != "" && f.DefaultInbound != "deny" && f.DefaultInbound != "allow" {
			return errors.New("default_inbound must be deny or allow")
		}
		if f.Rules != nil {
			if len(*f.Rules) > 100 {
				return errors.New("at most 100 rules are allowed")
			}
			for _, r := range *f.Rules {
				if r.Port < 1 || r.Port > 65535 || (r.PortEnd != 0 && (r.PortEnd < r.Port || r.PortEnd > 65535)) {
					return errors.New("a rule needs a valid port")
				}
				if (r.Action != "allow" && r.Action != "deny") || (r.Protocol != "tcp" && r.Protocol != "udp") {
					return errors.New("a rule must allow or deny tcp or udp")
				}
				if r.Source != "" {
					if p, err := netip.ParsePrefix(r.Source); err != nil || p != p.Masked() {
						return fmt.Errorf("%q is not a network such as 192.168.1.0/24", r.Source)
					}
				}
			}
		}
	}
	return nil
}

// Fitting leaves out what a device cannot do, for example rules on macOS.
func (c Change) Fitting(r Report) Change {
	var out Change
	if c.SSH != nil && r.SSH != nil && r.SSH.Installed {
		s := *c.SSH
		if r.OS == "darwin" {
			s.Ports = nil
		}
		out.SSH = &s
	}
	if c.Firewall != nil && r.Firewall != nil {
		f, can := *c.Firewall, r.Firewall.Features
		if !slices.Contains(can, "enable") {
			f.Enabled = nil
		}
		if !slices.Contains(can, "default") {
			f.DefaultInbound = ""
		}
		if !slices.Contains(can, "stealth") {
			f.Stealth = nil
		}
		if !slices.Contains(can, "rules") {
			f.Rules = nil
		}
		out.Firewall = &f
	}
	return out
}

func onOff(b bool) string {
	if b {
		return "on"
	}
	return "off"
}

func list[T any](items []T, none string) string {
	if len(items) == 0 {
		return none
	}
	parts := make([]string, len(items))
	for i, v := range items {
		parts[i] = fmt.Sprint(v)
	}
	return strings.Join(parts, ", ")
}

var rootName = map[string]string{"no": "off", "forced-commands-only": "for fixed commands only", "prohibit-password": "with key only", "yes": "on"}

// Compare lists where a device differs from the wanted settings and returns the
// change that would make it match. Unknown settings are skipped, not guessed.
func Compare(want Change, r Report) ([]Step, Change) {
	want = want.Fitting(r)
	steps, fix := []Step{}, Change{}
	if want.SSH != nil && r.SSH.Config != nil {
		w, now, f := *want.SSH, *r.SSH.Config, SSHSettings{}
		if w.PasswordAuth != nil && *w.PasswordAuth != now.PasswordAuth {
			f.PasswordAuth = w.PasswordAuth
			steps = append(steps, Step{"Password login", onOff(now.PasswordAuth), onOff(*w.PasswordAuth), *w.PasswordAuth})
		}
		if w.PubkeyAuth != nil && *w.PubkeyAuth != now.PubkeyAuth {
			f.PubkeyAuth = w.PubkeyAuth
			steps = append(steps, Step{"Key login", onOff(now.PubkeyAuth), onOff(*w.PubkeyAuth), !*w.PubkeyAuth})
		}
		rank := map[string]int{"no": 0, "forced-commands-only": 1, "prohibit-password": 2, "yes": 3}
		if w.RootLogin != nil && *w.RootLogin != now.RootLogin {
			f.RootLogin = w.RootLogin
			steps = append(steps, Step{"Root login", rootName[now.RootLogin], rootName[*w.RootLogin], rank[*w.RootLogin] > rank[now.RootLogin]})
		}
		if w.Ports != nil && !slices.Equal(w.Ports, now.Ports) {
			f.Ports = w.Ports
			steps = append(steps, Step{"SSH port", list(now.Ports, "22"), list(w.Ports, "22"), false})
		}
		if w.AllowUsers != nil && !slices.Equal(*w.AllowUsers, now.AllowUsers) && len(*w.AllowUsers)+len(now.AllowUsers) > 0 {
			f.AllowUsers = w.AllowUsers
			steps = append(steps, Step{"Allowed users", list(now.AllowUsers, "everybody"), list(*w.AllowUsers, "everybody"), admitsMore(now.AllowUsers, *w.AllowUsers)})
		}
		if w.MaxAuthTries != nil && *w.MaxAuthTries != now.MaxAuthTries {
			f.MaxAuthTries = w.MaxAuthTries
			steps = append(steps, Step{"Login attempts per connection", fmt.Sprint(now.MaxAuthTries), fmt.Sprint(*w.MaxAuthTries), *w.MaxAuthTries > max(6, now.MaxAuthTries)})
		}
		if w.X11Forwarding != nil && *w.X11Forwarding != now.X11Forwarding {
			f.X11Forwarding = w.X11Forwarding
			steps = append(steps, Step{"X11 forwarding", onOff(now.X11Forwarding), onOff(*w.X11Forwarding), *w.X11Forwarding})
		}
		if len(steps) > 0 {
			fix.SSH = &f
		}
	}
	before := len(steps)
	if want.Firewall != nil {
		w, now, f := *want.Firewall, *r.Firewall, FirewallSettings{}
		if w.Enabled != nil && now.Enabled != nil && *w.Enabled != *now.Enabled {
			f.Enabled = w.Enabled
			steps = append(steps, Step{"Firewall", onOff(*now.Enabled), onOff(*w.Enabled), !*w.Enabled})
		}
		inbound := map[string]string{"deny": "blocked", "allow": "let in"}
		if w.DefaultInbound != "" && now.DefaultInbound != "" && w.DefaultInbound != now.DefaultInbound {
			f.DefaultInbound = w.DefaultInbound
			steps = append(steps, Step{"Other incoming connections", inbound[now.DefaultInbound], inbound[w.DefaultInbound], w.DefaultInbound == "allow"})
		}
		if w.Stealth != nil && now.Stealth != nil && *w.Stealth != *now.Stealth {
			f.Stealth = w.Stealth
			steps = append(steps, Step{"Stealth mode", onOff(*now.Stealth), onOff(*w.Stealth), !*w.Stealth})
		}
		if w.Rules != nil && now.Complete {
			same := func(a Rule) func(Rule) bool {
				return func(b Rule) bool { a.Label, b.Label, a.ID, b.ID = "", "", "", ""; return a == b }
			}
			changed := false
			for _, rule := range *w.Rules {
				if !slices.ContainsFunc(now.Rules, same(rule)) {
					changed = true
					steps = append(steps, Step{"Rule", "none", rule.Describe(), rule.Public()})
				}
			}
			for _, rule := range now.Rules {
				if !slices.ContainsFunc(*w.Rules, same(rule)) {
					changed = true
					steps = append(steps, Step{"Rule", rule.Describe(), "removed", rule.Action == "deny"})
				}
			}
			if changed {
				f.Rules = w.Rules
			}
		}
		if len(steps) > before {
			fix.Firewall = &f
		}
	}
	return steps, fix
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

// admitsMore reports whether a list of allowed users lets somebody in who could
// not sign in before. An empty list means everybody.
func admitsMore(now, want []string) bool {
	return len(now) > 0 && (len(want) == 0 || slices.ContainsFunc(want, func(u string) bool { return !slices.Contains(now, u) }))
}

func (r Rule) Describe() string {
	verb := map[string]string{"allow": "let in ", "deny": "block "}[r.Action]
	out := fmt.Sprintf("%s%s %d", verb, strings.ToUpper(r.Protocol), r.Port)
	if r.PortEnd > r.Port {
		out += fmt.Sprintf("–%d", r.PortEnd)
	}
	switch {
	case r.Source != "":
		out += " from " + r.Source
	case r.Interface == "":
		out += " from everywhere"
	}
	if r.Interface != "" {
		out += " on " + r.Interface
	}
	return out
}

package helper

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/vctr/compute-hub/services/agent/internal/firewall"
	"github.com/vctr/compute-hub/services/agent/internal/host"
	"github.com/vctr/compute-hub/services/agent/internal/sshconf"
)

// Areas a device owner can permit.
var Areas = []string{"ssh", "firewall"}

// Config is the policy on the device. Only an administrator of the device can
// write it; the control plane cannot.
type Config struct {
	DeviceID  string `json:"device_id"`
	ServerKey string `json:"server_key"`
	// User is the account the agent runs as, the only one that may connect.
	User string `json:"user"` // name, or SID on Windows
	UID  int    `json:"uid"`
	// Allow lists the areas that may be changed.
	Allow []string `json:"allow"`
	// AllowWeaken permits changes that lower the protection, such as turning
	// password login on. Off unless the owner asks for it.
	AllowWeaken bool `json:"allow_weaken"`
	Disabled    bool `json:"disabled"`
}

func strictJSON(raw []byte, v any) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return err
	}
	if _, err := dec.Token(); err != io.EOF {
		return fmt.Errorf("unexpected data after the message")
	}
	return nil
}

func LoadConfig(sys host.System, path string) (Config, error) {
	raw, err := sys.ReadFile(path)
	if err != nil {
		return Config{}, err
	}
	var c Config
	if err := strictJSON(raw, &c); err != nil {
		return Config{}, fmt.Errorf("%s: %w", path, err)
	}
	return c, c.Validate()
}

func SaveConfig(sys host.System, path string, c Config) error {
	if err := c.Validate(); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	return sys.WriteFile(path, append(raw, '\n'), 0o600)
}

func (c Config) Validate() error {
	if _, err := ParseKey(c.ServerKey); err != nil {
		return err
	}
	if !changeRE.MatchString(c.DeviceID) || c.User == "" {
		return fmt.Errorf("a valid device id and the user are required")
	}
	for _, a := range c.Allow {
		if !slices.Contains(Areas, a) {
			return fmt.Errorf("unknown area %q (use %s)", a, strings.Join(Areas, ", "))
		}
	}
	return nil
}

var rootRank = map[string]int{"no": 0, "forced-commands-only": 1, "prohibit-password": 2, "yes": 3}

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
	out := make([]string, len(items))
	for i, v := range items {
		out[i] = fmt.Sprint(v)
	}
	return strings.Join(out, ", ")
}

// sshSteps says what a change does and which parts lower the protection.
func sshSteps(now sshconf.Effective, want sshconf.Settings) []Step {
	out := []Step{}
	add := func(setting, from, to string, weakens bool) {
		if from != to {
			out = append(out, Step{setting, from, to, weakens})
		}
	}
	if want.PasswordAuth != nil {
		add("Password login", onOff(now.PasswordAuth), onOff(*want.PasswordAuth), *want.PasswordAuth)
	}
	if want.PubkeyAuth != nil {
		add("Key login", onOff(now.PubkeyAuth), onOff(*want.PubkeyAuth), !*want.PubkeyAuth)
	}
	if want.RootLogin != nil {
		label := map[string]string{"no": "off", "forced-commands-only": "for fixed commands only", "prohibit-password": "with key only", "yes": "on"}
		add("Root login", label[now.RootLogin], label[*want.RootLogin], rootRank[*want.RootLogin] > rootRank[now.RootLogin])
	}
	if want.Ports != nil {
		add("SSH port", list(now.Ports, "22"), list(want.Ports, "22"), false)
	}
	if want.AllowUsers != nil {
		// An empty list means everybody.
		weakens := len(now.AllowUsers) > 0 && (len(*want.AllowUsers) == 0 ||
			slices.ContainsFunc(*want.AllowUsers, func(u string) bool { return !slices.Contains(now.AllowUsers, u) }))
		add("Allowed users", list(now.AllowUsers, "everybody"), list(*want.AllowUsers, "everybody"), weakens)
	}
	if want.MaxAuthTries != nil {
		add("Login attempts per connection", fmt.Sprint(now.MaxAuthTries), fmt.Sprint(*want.MaxAuthTries), *want.MaxAuthTries > max(6, now.MaxAuthTries))
	}
	if want.X11Forwarding != nil {
		add("X11 forwarding", onOff(now.X11Forwarding), onOff(*want.X11Forwarding), *want.X11Forwarding)
	}
	return out
}

func firewallSteps(now firewall.State, want firewall.Settings) []Step {
	out := []Step{}
	add := func(setting, from, to string, weakens bool) {
		if from != to {
			out = append(out, Step{setting, from, to, weakens})
		}
	}
	state := func(b *bool) string {
		if b == nil {
			return "unknown"
		}
		return onOff(*b)
	}
	if want.Enabled != nil {
		add("Firewall", state(now.Enabled), onOff(*want.Enabled), !*want.Enabled)
	}
	if want.DefaultInbound != "" {
		label := map[string]string{"deny": "blocked", "allow": "let in", "": "unknown"}
		add("Other incoming connections", label[now.DefaultInbound], label[want.DefaultInbound], want.DefaultInbound == "allow")
	}
	if want.Stealth != nil {
		add("Stealth mode", state(now.Stealth), onOff(*want.Stealth), !*want.Stealth)
	}
	if want.Rules != nil {
		same := func(a firewall.Rule) func(firewall.Rule) bool {
			return func(b firewall.Rule) bool { a.Label, b.Label = "", ""; return a == b }
		}
		for _, r := range *want.Rules {
			if !slices.ContainsFunc(now.Rules, same(r)) {
				out = append(out, Step{"Rule", "none", describe(r), r.Public()})
			}
		}
		for _, r := range now.Rules {
			if !slices.ContainsFunc(*want.Rules, same(r)) {
				out = append(out, Step{"Rule", describe(r), "removed", r.Action == "deny"})
			}
		}
	}
	return out
}

func describe(r firewall.Rule) string {
	verb := "let in "
	if r.Action == "deny" {
		verb = "block "
	}
	port := fmt.Sprint(r.Port)
	if r.PortEnd > r.Port {
		port += "–" + fmt.Sprint(r.PortEnd)
	}
	out := verb + strings.ToUpper(r.Protocol) + " " + port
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

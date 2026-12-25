package firewall

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"strings"

	"github.com/vctr/compute-hub/services/agent/internal/host"
)

// ---------- macOS: the application firewall has no rules per port ----------

type macOS struct{ sys host.System }

const socketfilterfw = "/usr/libexec/ApplicationFirewall/socketfilterfw"

func (macOS) Name() string       { return "macos" }
func (macOS) Features() []string { return []string{"enable", "stealth"} }

func (m macOS) Read(ctx context.Context) State {
	st := State{Engine: "macos", DefaultInbound: "allow", Rules: []Rule{}, Foreign: []string{}, Complete: true, Features: m.Features(),
		Note: "The macOS firewall decides per program, not per port."}
	if out, err := m.sys.Run(ctx, socketfilterfw, "--getglobalstate"); err == nil {
		low := strings.ToLower(out)
		st.Enabled = ptr(strings.Contains(low, "enabled") || strings.Contains(low, "state = 1") || strings.Contains(low, "state = 2"))
	}
	if out, err := m.sys.Run(ctx, socketfilterfw, "--getstealthmode"); err == nil {
		low := strings.ToLower(out)
		st.Stealth = ptr(strings.Contains(low, "enabled") || strings.Contains(low, "mode is on"))
	}
	return st
}

func onOff(b bool) string {
	if b {
		return "on"
	}
	return "off"
}

func (m macOS) Apply(ctx context.Context, want Settings, _ []Rule) error {
	if want.Enabled != nil {
		if _, err := m.sys.Run(ctx, socketfilterfw, "--setglobalstate", onOff(*want.Enabled)); err != nil {
			return err
		}
	}
	if want.Stealth != nil {
		if _, err := m.sys.Run(ctx, socketfilterfw, "--setstealthmode", onOff(*want.Stealth)); err != nil {
			return err
		}
	}
	// The tool reports success even when a profile forbids the change.
	now := m.Read(ctx)
	if (want.Enabled != nil && (now.Enabled == nil || *now.Enabled != *want.Enabled)) ||
		(want.Stealth != nil && (now.Stealth == nil || *now.Stealth != *want.Stealth)) {
		return errors.New("macOS did not take over the firewall setting; a profile may manage it")
	}
	return nil
}

func (m macOS) Backup(ctx context.Context, dir string) error {
	st := m.Read(ctx)
	if st.Enabled == nil {
		return errors.New("the firewall state cannot be read")
	}
	raw, err := json.Marshal(Settings{Enabled: st.Enabled, Stealth: st.Stealth})
	if err != nil {
		return err
	}
	return m.sys.WriteFile(path.Join(dir, "macos.json"), raw, 0o600)
}

func (m macOS) Restore(ctx context.Context, dir string) error {
	raw, err := m.sys.ReadFile(path.Join(dir, "macos.json"))
	if err != nil {
		return err
	}
	var s Settings
	if err := json.Unmarshal(raw, &s); err != nil {
		return err
	}
	return m.Apply(ctx, s, nil)
}

// ---------- Windows ----------

type windows struct{ sys host.System }

func (windows) Name() string { return "windows" }
func (windows) Features() []string {
	return []string{"enable", "default", "rules", "interface", "adapter_names"}
}

func (w windows) powershell(ctx context.Context, script string) (string, error) {
	// Without the exit, a last command that quietly found nothing counts as a failure.
	// A real error has ended the script before.
	return w.sys.Run(ctx, "powershell.exe", "-NoProfile", "-NonInteractive", "-Command", "$ErrorActionPreference='Stop'; "+script+"; exit 0")
}

const winRead = `$p=@(Get-NetFirewallProfile | Select-Object @{n='on';e={[string]$_.Enabled}},@{n='inbound';e={[string]$_.DefaultInboundAction}});` +
	`$r=@(Get-NetFirewallRule -Direction Inbound -Enabled True -Action Allow -ErrorAction SilentlyContinue | Where-Object { $_.Name -like 'orbit-*' -or $_.Name -like '*SSH*' -or $_.Name -like 'RemoteDesktop*' } | ForEach-Object { $f=$_ | Get-NetFirewallPortFilter; [pscustomobject]@{name=$_.Name;port=[string]($f.LocalPort -join ',');protocol=[string]$f.Protocol} });` +
	`[pscustomobject]@{profiles=$p;rules=$r} | ConvertTo-Json -Depth 4 -Compress`

func (w windows) Read(ctx context.Context) State {
	st := State{Engine: "windows", Rules: []Rule{}, Foreign: []string{}, Features: w.Features()}
	out, err := w.powershell(ctx, winRead)
	if err != nil {
		return st
	}
	var v struct {
		Profiles []struct{ On, Inbound string }
		Rules    []struct{ Name, Port, Protocol string }
	}
	if json.Unmarshal([]byte(strings.TrimSpace(out)), &v) != nil || len(v.Profiles) == 0 {
		return st
	}
	// Protected only when every profile is.
	on, inbound := true, "deny"
	for _, p := range v.Profiles {
		on = on && strings.EqualFold(p.On, "True")
		if strings.EqualFold(p.Inbound, "Allow") {
			inbound = "allow"
		}
	}
	st.Enabled, st.DefaultInbound, st.Complete = &on, inbound, true
	for _, r := range v.Rules {
		if id, ok := strings.CutPrefix(r.Name, "orbit-"); ok {
			st.Rules = append(st.Rules, Rule{ID: id, Label: r.Name})
			continue
		}
		st.Foreign = append(st.Foreign, "allow "+r.Name+" "+strings.ReplaceAll(r.Port, ",", " "))
	}
	return st
}

// Every inserted value has passed Validate; quotes are doubled all the same.
func quote(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }

func (w windows) Apply(ctx context.Context, want Settings, known []Rule) error {
	if want.Rules != nil {
		remove, add := changes(known, *want.Rules)
		// A changed rule keeps its id, so the old one has to go first here.
		for _, r := range remove {
			if _, err := w.powershell(ctx, "Remove-NetFirewallRule -Name "+quote("orbit-"+r.ID)+" -ErrorAction SilentlyContinue"); err != nil {
				return err
			}
		}
		for _, r := range add {
			label := r.Label
			if label == "" {
				label = r.ID
			}
			action := map[string]string{"allow": "Allow", "deny": "Block"}[r.Action]
			script := fmt.Sprintf("New-NetFirewallRule -Name %s -DisplayName %s -Group 'Orbit' -Direction Inbound -Action %s -Protocol %s -LocalPort %s",
				quote("orbit-"+r.ID), quote("Orbit: "+label), action, strings.ToUpper(r.Protocol), quote(r.ports("-")))
			if r.Source != "" {
				script += " -RemoteAddress " + quote(r.Source)
			}
			if r.Interface != "" {
				script += " -InterfaceAlias " + quote(r.Interface)
			}
			if _, err := w.powershell(ctx, script+" | Out-Null"); err != nil {
				return err
			}
		}
	}
	set := ""
	if want.DefaultInbound != "" {
		set += " -DefaultInboundAction " + map[string]string{"deny": "Block", "allow": "Allow"}[want.DefaultInbound]
	}
	if want.Enabled != nil {
		set += " -Enabled " + map[bool]string{true: "True", false: "False"}[*want.Enabled]
	}
	if set == "" {
		return nil
	}
	_, err := w.powershell(ctx, "Set-NetFirewallProfile -All"+set)
	return err
}

func (w windows) Backup(ctx context.Context, dir string) error {
	_, err := w.sys.Run(ctx, "netsh.exe", "advfirewall", "export", dir+`\firewall.wfw`)
	return err
}

func (w windows) Restore(ctx context.Context, dir string) error {
	_, err := w.sys.Run(ctx, "netsh.exe", "advfirewall", "import", dir+`\firewall.wfw`)
	return err
}

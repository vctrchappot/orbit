package firewall

import (
	"context"
	"errors"
	"os"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/vctr/compute-hub/services/agent/internal/host"
)

// ---------- ufw ----------

type ufw struct{ sys host.System }

const ufwBin = "/usr/sbin/ufw"

var ufwFiles = []string{"/etc/ufw/ufw.conf", "/etc/ufw/user.rules", "/etc/ufw/user6.rules", "/etc/default/ufw"}

func (ufw) Name() string       { return "ufw" }
func (ufw) Features() []string { return []string{"enable", "default", "rules", "interface"} }

var orbitComment = regexp.MustCompile(`comment '?orbit:([a-z0-9_-]+)`)

func (u ufw) Read(ctx context.Context) State {
	st := State{Engine: "ufw", Rules: []Rule{}, Foreign: []string{}, Features: u.Features()}
	if raw, err := u.sys.ReadFile("/etc/ufw/ufw.conf"); err == nil {
		st.Enabled = ptr(strings.Contains(strings.ToLower(string(raw)), "enabled=yes"))
	}
	if raw, err := u.sys.ReadFile("/etc/default/ufw"); err == nil {
		st.DefaultInbound = "deny"
		if strings.Contains(strings.ToUpper(string(raw)), `DEFAULT_INPUT_POLICY="ACCEPT"`) {
			st.DefaultInbound = "allow"
		}
	}
	out, err := u.sys.Run(ctx, ufwBin, "show", "added")
	if err != nil {
		return st // needs root
	}
	st.Complete = true
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "ufw ") {
			continue
		}
		if m := orbitComment.FindStringSubmatch(line); m != nil {
			st.Rules = append(st.Rules, Rule{ID: m[1], Label: line})
			continue
		}
		st.Foreign = append(st.Foreign, strings.TrimPrefix(line, "ufw "))
	}
	return st
}

func (u ufw) args(r Rule) []string {
	args := []string{r.Action}
	if r.Interface != "" {
		args = append(args, "in", "on", r.Interface)
	}
	source := r.Source
	if source == "" {
		source = "any"
	}
	return append(args, "from", source, "to", "any", "port", r.ports(":"), "proto", r.Protocol)
}

func (u ufw) Apply(ctx context.Context, want Settings, known []Rule) error {
	run := func(args ...string) error {
		_, err := u.sys.Run(ctx, ufwBin, args...)
		return err
	}
	if want.DefaultInbound != "" {
		if err := run("default", want.DefaultInbound, "incoming"); err != nil {
			return err
		}
	}
	if want.Rules != nil {
		remove, add := changes(known, *want.Rules)
		// New rules first: nothing that stays allowed is closed in between.
		for _, r := range add {
			args := append(u.args(r), "comment", "orbit:"+r.ID)
			if r.Action == "deny" {
				args = append([]string{"prepend"}, args...) // the first match decides
			}
			if err := run(args...); err != nil {
				return err
			}
		}
		for _, r := range remove {
			if err := run(append([]string{"--force", "delete"}, u.args(r)...)...); err != nil {
				return err
			}
		}
	}
	if want.Enabled != nil {
		if *want.Enabled {
			return run("--force", "enable")
		}
		return run("disable")
	}
	return nil
}

func (u ufw) Backup(_ context.Context, dir string) error { return copyInto(u.sys, dir, ufwFiles) }

func (u ufw) Restore(ctx context.Context, dir string) error {
	if err := copyBack(u.sys, dir, ufwFiles); err != nil {
		return err
	}
	conf, err := u.sys.ReadFile("/etc/ufw/ufw.conf")
	if err != nil {
		return err
	}
	if strings.Contains(strings.ToLower(string(conf)), "enabled=yes") {
		// enable also reloads, whatever state the failed change left behind.
		_, err = u.sys.Run(ctx, ufwBin, "--force", "enable")
		if err == nil {
			_, err = u.sys.Run(ctx, ufwBin, "reload")
		}
		return err
	}
	_, err = u.sys.Run(ctx, ufwBin, "disable")
	return err
}

func copyInto(sys host.System, dir string, files []string) error {
	for _, f := range files {
		raw, err := sys.ReadFile(f)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if err := sys.WriteFile(path.Join(dir, strings.ReplaceAll(strings.TrimPrefix(f, "/"), "/", "_")), raw, 0o600); err != nil {
			return err
		}
	}
	return nil
}

func copyBack(sys host.System, dir string, files []string) error {
	for _, f := range files {
		raw, err := sys.ReadFile(path.Join(dir, strings.ReplaceAll(strings.TrimPrefix(f, "/"), "/", "_")))
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if err := sys.WriteFile(f, raw, 0o640); err != nil {
			return err
		}
	}
	return nil
}

// ---------- firewalld ----------

type firewalld struct{ sys host.System }

const firewallCmd = "/usr/bin/firewall-cmd"

func (firewalld) Name() string       { return "firewalld" }
func (firewalld) Features() []string { return []string{"enable", "rules"} }

func (f firewalld) Read(ctx context.Context) State {
	st := State{Engine: "firewalld", DefaultInbound: "deny", Rules: []Rule{}, Foreign: []string{}, Features: f.Features()}
	out, err := f.sys.Run(ctx, "systemctl", "is-active", "firewalld")
	st.Enabled = ptr(err == nil && strings.TrimSpace(out) == "active")
	if !*st.Enabled {
		st.Complete = true
		return st
	}
	out, err = f.sys.Run(ctx, firewallCmd, "--list-all")
	if err != nil {
		return st
	}
	st.Complete = true
	inRich := false
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		key, value, _ := strings.Cut(line, ":")
		switch {
		case line == "":
		case key == "services":
			for _, s := range strings.Fields(value) {
				st.Foreign = append(st.Foreign, "service "+s)
			}
		case key == "ports":
			for _, p := range strings.Fields(value) {
				st.Foreign = append(st.Foreign, "accept "+p)
			}
		case key == "target" && strings.Contains(value, "ACCEPT"):
			st.DefaultInbound = "allow"
		case key == "rich rules":
			inRich = true
		case inRich && strings.HasPrefix(line, "rule"):
			st.Foreign = append(st.Foreign, line)
		}
	}
	return st
}

// rich renders the rule. Without a source it needs one line per address family.
func (f firewalld) rich(r Rule) []string {
	verdict := map[string]string{"allow": "accept", "deny": "drop"}[r.Action]
	families := []string{"ipv4", "ipv6"}
	source := ""
	if r.Source != "" {
		source = ` source address="` + r.Source + `"`
		families = families[:1]
		if strings.Contains(r.Source, ":") {
			families = []string{"ipv6"}
		}
	}
	var out []string
	for _, family := range families {
		out = append(out, `rule family="`+family+`"`+source+` port port="`+r.ports("-")+`" protocol="`+r.Protocol+`" `+verdict)
	}
	return out
}

func (f firewalld) Apply(ctx context.Context, want Settings, known []Rule) error {
	run := func(args ...string) error {
		_, err := f.sys.Run(ctx, firewallCmd, args...)
		return err
	}
	// The permanent configuration can be edited while the service is off.
	tool := func(args ...string) error {
		_, err := f.sys.Run(ctx, "/usr/bin/firewall-offline-cmd", args...)
		return err
	}
	active := *f.Read(ctx).Enabled
	if want.Rules != nil {
		remove, add := changes(known, *want.Rules)
		edit := func(verb string, rules []Rule) error {
			for _, r := range rules {
				for _, rich := range f.rich(r) {
					var err error
					if active {
						err = run("--permanent", "--"+verb+"-rich-rule="+rich)
					} else {
						err = tool("--" + verb + "-rich-rule=" + rich)
					}
					if err != nil {
						return err
					}
				}
			}
			return nil
		}
		if err := errors.Join(edit("add", add), edit("remove", remove)); err != nil {
			return err
		}
		if active {
			if err := run("--reload"); err != nil {
				return err
			}
		}
	}
	if want.Enabled != nil && *want.Enabled != active {
		verb := "disable"
		if *want.Enabled {
			verb = "enable"
		}
		_, err := f.sys.Run(ctx, "systemctl", verb, "--now", "firewalld")
		return err
	}
	return nil
}

func (f firewalld) files() []string {
	zones, _ := f.sys.Glob("/etc/firewalld/zones/*.xml")
	slices.Sort(zones)
	return append(zones, "/etc/firewalld/firewalld.conf")
}

func (f firewalld) Backup(ctx context.Context, dir string) error {
	files := f.files()
	active := "off"
	if *f.Read(ctx).Enabled {
		active = "on"
	}
	list := active + "\n" + strings.Join(files, "\n")
	return errors.Join(copyInto(f.sys, dir, files), f.sys.WriteFile(path.Join(dir, "firewalld.txt"), []byte(list), 0o600))
}

func (f firewalld) Restore(ctx context.Context, dir string) error {
	raw, err := f.sys.ReadFile(path.Join(dir, "firewalld.txt"))
	if err != nil {
		return err
	}
	lines := strings.Split(string(raw), "\n")
	before := lines[1:]
	// A zone file that did not exist before was created by the change.
	for _, now := range f.files() {
		if !slices.Contains(before, now) {
			_ = f.sys.Remove(now)
		}
	}
	if err := copyBack(f.sys, dir, before); err != nil {
		return err
	}
	if lines[0] == "off" {
		_, err = f.sys.Run(ctx, "systemctl", "disable", "--now", "firewalld")
		return err
	}
	if _, err = f.sys.Run(ctx, "systemctl", "enable", "--now", "firewalld"); err != nil {
		return err
	}
	_, err = f.sys.Run(ctx, firewallCmd, "--reload")
	return err
}

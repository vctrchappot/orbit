package helper

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/vctr/compute-hub/services/agent/internal/firewall"
	"github.com/vctr/compute-hub/services/agent/internal/host"
	"github.com/vctr/compute-hub/services/agent/internal/sshconf"
)

const (
	testKey  = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIOMqqnkVzrm0SdG6UOoqKLsabgH5C9okWi0dh2l9GKJl"
	mainConf = "Include /etc/ssh/sshd_config.d/*.conf\nUsePAM yes\nX11Forwarding yes\n"
	dropIn   = "/etc/ssh/sshd_config.d/00-orbit.conf"
)

func ptr[T any](v T) *T { return &v }

// machine is a Linux box with sshd and ufw in memory.
type machine struct {
	*host.Fake
	rules   []string
	sshDown bool   // sshd stops answering after a reload
	fail    string // a command containing this fails
}

func newMachine() *machine {
	m := &machine{Fake: &host.Fake{System: "linux", Files: map[string]string{
		"/usr/sbin/sshd":                 "",
		"/usr/sbin/ufw":                  "",
		"/etc/ssh/sshd_config":           mainConf,
		"/etc/ufw/ufw.conf":              "ENABLED=no\n",
		"/etc/default/ufw":               "DEFAULT_INPUT_POLICY=\"DROP\"\n",
		"/etc/ufw/user.rules":            "",
		"/home/ann/.ssh/authorized_keys": testKey + " ann\n",
	}}}
	m.Commands = m.run
	return m
}

func (m *machine) run(line string) (string, error) {
	if m.fail != "" && strings.Contains(line, m.fail) {
		return "", errors.New("it broke")
	}
	switch {
	case line == "/usr/sbin/sshd -T":
		p, err := sshconf.Parse(m.Fake, "/etc/ssh/sshd_config")
		if err != nil {
			return "", err
		}
		var b strings.Builder
		for k, values := range p.Values {
			for i, v := range values {
				if i == 0 || k == "port" || k == "allowusers" {
					fmt.Fprintf(&b, "%s %s\n", k, v)
				}
			}
		}
		return b.String(), nil
	case strings.HasPrefix(line, "/usr/sbin/sshd -t"):
		return "", nil
	case line == "/usr/sbin/ufw show added":
		return "Added user rules:\n" + strings.Join(m.rules, "\n"), nil
	case line == "/usr/sbin/ufw --force enable":
		m.Files["/etc/ufw/ufw.conf"] = "ENABLED=yes\n"
	case line == "/usr/sbin/ufw disable":
		m.Files["/etc/ufw/ufw.conf"] = "ENABLED=no\n"
	case line == "/usr/sbin/ufw reload":
		m.rules = nil
		if saved := m.Files["/etc/ufw/user.rules"]; saved != "" {
			m.rules = strings.Split(saved, "\n")
		}
	case strings.HasPrefix(line, "/usr/sbin/ufw --force delete "):
		spec := strings.TrimPrefix(line, "/usr/sbin/ufw --force delete ")
		m.rules = slices.DeleteFunc(m.rules, func(r string) bool { return strings.HasPrefix(r, "ufw "+spec) })
	case strings.HasPrefix(line, "/usr/sbin/ufw allow "), strings.HasPrefix(line, "/usr/sbin/ufw deny "):
		m.rules = append(m.rules, strings.TrimPrefix(line, "/usr/sbin/"))
		m.Files["/etc/ufw/user.rules"] = strings.Join(m.rules, "\n")
	case strings.Contains(line, "is-active ssh.socket"):
		return "inactive", errors.New("inactive")
	}
	return "", nil
}

type rig struct {
	t      *testing.T
	m      *machine
	e      *Engine
	key    ed25519.PrivateKey
	nonce  int
	clock  time.Time
	config Config
	dirs   Dirs
}

func newRig(t *testing.T, change func(*Config)) *rig {
	t.Helper()
	pub, key, _ := ed25519.GenerateKey(nil)
	r := &rig{t: t, m: newMachine(), key: key, clock: time.Date(2026, 5, 1, 10, 0, 0, 0, time.UTC)}
	r.config = Config{DeviceID: "dev_1", ServerKey: base64.StdEncoding.EncodeToString(pub), User: "ann", UID: 1000, Allow: []string{"ssh", "firewall"}}
	if change != nil {
		change(&r.config)
	}
	r.dirs = Dirs{Config: "/etc/orbit-helper/config.json", State: "/var/lib/orbit-helper", Log: "/var/log/orbit-helper.log"}
	r.boot()
	return r
}

func (r *rig) boot() {
	r.t.Helper()
	e, err := NewEngine(r.m, r.dirs, r.config)
	if err != nil {
		r.t.Fatal(err)
	}
	e.now = func() time.Time { return r.clock }
	e.ssh.pause = time.Millisecond
	e.ssh.homes = func(u string) (string, bool) { return "/home/" + u, true }
	e.ssh.dial = func(_ context.Context, port int) bool {
		p, _ := sshconf.Parse(r.m.Fake, "/etc/ssh/sshd_config")
		return !r.m.sshDown && slices.Contains(p.Effective().Ports, port)
	}
	r.e = e
}

func (r *rig) command(action string, c *Change) Command {
	r.nonce++
	return Command{Version: 1, DeviceID: "dev_1", Nonce: fmt.Sprintf("%06d-nonce-0123", r.nonce), IssuedAt: r.clock, Action: action, ChangeID: "chg_1", Change: c, Actor: "ann@example.com"}
}

func (r *rig) send(cmd Command) Response {
	r.t.Helper()
	env, err := Seal(r.key, cmd)
	if err != nil {
		r.t.Fatal(err)
	}
	return r.e.Handle(context.Background(), env)
}

func (r *rig) want(code string, res Response) Response {
	r.t.Helper()
	if code == "" && !res.OK || code != "" && (res.OK || res.Code != code) {
		r.t.Fatalf("want %q, got ok=%v %s: %s", code, res.OK, res.Code, res.Message)
	}
	return res
}

func sshOff() *Change { return &Change{SSH: &sshconf.Settings{PasswordAuth: ptr(false)}} }

func (r *rig) passwordLogin() bool {
	p, _ := sshconf.Parse(r.m.Fake, "/etc/ssh/sshd_config")
	return p.Effective().PasswordAuth
}

func TestApplyWaitsForKeep(t *testing.T) {
	r := newRig(t, nil)
	plan := r.want("", r.send(r.command(ActionPlan, sshOff())))
	if len(plan.Plan.Steps) != 1 || plan.Plan.Steps[0].To != "off" || !r.passwordLogin() {
		t.Fatalf("a dry run changed something: %+v", plan.Plan)
	}
	res := r.want("", r.send(r.command(ActionApply, sshOff())))
	if r.passwordLogin() || res.Status.Pending == nil || len(res.Status.Backups) != 1 {
		t.Fatalf("%+v", res.Status)
	}
	r.want("busy", r.send(r.command(ActionApply, sshOff())))
	wrong := r.command(ActionKeep, nil)
	wrong.ChangeID = "chg_2"
	r.want("not_pending", r.send(wrong))
	res = r.want("", r.send(r.command(ActionKeep, nil)))
	if res.Status.Pending != nil || r.passwordLogin() {
		t.Fatal("the change was not kept")
	}
	r.want("nothing", r.send(r.command(ActionApply, sshOff())))
}

func TestSilenceUndoes(t *testing.T) {
	r := newRig(t, nil)
	r.want("", r.send(r.command(ActionApply, sshOff())))
	r.e.expire("chg_1")
	if !r.passwordLogin() || r.m.Files[dropIn] != "" {
		t.Fatal("the change was not undone")
	}
	r.want("not_pending", r.send(r.command(ActionKeep, nil)))
	if !strings.Contains(r.m.Files["/var/log/orbit-helper.log"], "nobody confirmed") {
		t.Fatal("the log does not say so")
	}
}

func TestRestartUndoes(t *testing.T) {
	r := newRig(t, nil)
	r.want("", r.send(r.command(ActionApply, sshOff())))
	r.e.stopTimer()
	r.boot() // power loss
	if r.passwordLogin() {
		t.Fatal("test setup")
	}
	r.e.Start(context.Background())
	if !r.passwordLogin() || r.e.PendingChange() != nil {
		t.Fatal("an unconfirmed change survived a restart")
	}
}

func TestBrokenServerUndoes(t *testing.T) {
	r := newRig(t, nil)
	r.e.ssh.dial = func(context.Context, int) bool { return r.m.Files[dropIn] == "" } // the new settings break sshd
	res := r.want("rolled_back", r.send(r.command(ActionApply, sshOff())))
	if !r.passwordLogin() || !strings.Contains(res.Message, "port 22") {
		t.Fatal(res.Message)
	}
	// A firewall command that fails half way.
	r = newRig(t, nil)
	r.m.fail = "able" // neither enable nor disable
	r.m.sshDown = true
	r.want("rollback_failed", r.send(r.command(ActionApply, &Change{Firewall: &firewall.Settings{Enabled: ptr(true)}, SSH: sshOff().SSH})))
	if !r.passwordLogin() {
		t.Fatal("SSH must come back although the firewall cannot")
	}
	if r.e.PendingChange() == nil {
		t.Fatal("a failed way back must be tried again")
	}
	r.m.fail = ""
	r.e.Start(context.Background())
	if r.e.PendingChange() != nil {
		t.Fatal("the next start did not finish the way back")
	}
}

// systemd refuses to start a unit too often, and then nothing listens.
func TestUndoBringsSSHBack(t *testing.T) {
	r := newRig(t, nil)
	socket, starts, stuck := "active", 0, true
	other := r.m.Commands
	r.m.Commands = func(line string) (string, error) {
		switch line {
		case "systemctl is-active ssh.socket":
			if socket != "active" {
				return socket + "\n", errors.New("exit status 3")
			}
			return socket + "\n", nil
		case "systemctl reset-failed ssh.socket":
			starts = 0
			return "", nil
		case "systemctl stop ssh.service":
			stuck = false
			return "", nil
		case "systemctl restart ssh.socket":
			if starts++; starts > 5 || stuck && r.m.Files[dropIn] == "" {
				socket = "inactive"
				return "", errors.New("Job failed")
			}
			socket = "active"
			return "", nil
		}
		return other(line)
	}
	r.e.ssh.dial = func(context.Context, int) bool { return socket == "active" }
	for i := range 8 {
		stuck = true
		r.want("", r.send(r.command(ActionApply, sshOff())))
		if i%2 == 0 {
			socket = "failed" // it broke while waiting for the confirmation
		}
		r.want("", r.send(r.command(ActionRollback, nil)))
		if socket != "active" || !r.passwordLogin() {
			t.Fatalf("round %d: SSH is %s after the change was undone", i, socket)
		}
	}
	// An undo that leaves SSH dead must not look like a success.
	r.want("", r.send(r.command(ActionApply, sshOff())))
	r.e.ssh.dial = func(context.Context, int) bool { return false }
	if res := r.send(r.command(ActionRollback, nil)); res.OK || r.e.PendingChange() == nil {
		t.Fatal("a dead SSH server was reported as undone")
	}
}

func TestNobodyIsLockedOut(t *testing.T) {
	for name, c := range map[string]struct {
		prepare func(*rig)
		change  Change
		code    string
	}{
		"no key":     {func(r *rig) { delete(r.m.Files, "/home/ann/.ssh/authorized_keys") }, *sshOff(), "lockout"},
		"only probe": {func(r *rig) { r.m.Files["/home/ann/.ssh/authorized_keys"] = `restrict,command="true" ` + testKey }, *sshOff(), "lockout"},
		"other user": {nil, Change{SSH: &sshconf.Settings{PasswordAuth: ptr(false), AllowUsers: &[]string{"bob"}}}, "lockout"},
		"root disabled": {func(r *rig) {
			delete(r.m.Files, "/home/ann/.ssh/authorized_keys")
			r.m.Files["/home/root/.ssh/authorized_keys"] = testKey
		}, Change{SSH: &sshconf.Settings{PasswordAuth: ptr(false), RootLogin: ptr("no")}}, "lockout"},
		"nothing left": {nil, Change{SSH: &sshconf.Settings{PasswordAuth: ptr(false), PubkeyAuth: ptr(false)}}, "lockout"},
		"firewall":     {nil, Change{Firewall: &firewall.Settings{Enabled: ptr(true)}}, "lockout"},
		"new port":     {func(r *rig) { r.m.Files["/etc/ufw/ufw.conf"] = "ENABLED=yes"; r.m.rules = []string{"ufw allow 22/tcp"} }, Change{SSH: &sshconf.Settings{Ports: []int{2222}}}, "lockout"},
		"conflict":     {func(r *rig) { r.m.Files["/etc/ssh/sshd_config"] = mainConf + "Port 22\n" }, Change{SSH: &sshconf.Settings{Ports: []int{2222}}}, "conflict"},
		"block ssh":    {nil, Change{Firewall: &firewall.Settings{Enabled: ptr(true), Rules: &[]firewall.Rule{{ID: "a", Action: "allow", Protocol: "tcp", Port: 22, Source: "100.64.0.0/10"}, {ID: "b", Action: "deny", Protocol: "tcp", Port: 1, PortEnd: 1000}}}}, "lockout"},
		"weaker":       {nil, Change{SSH: &sshconf.Settings{RootLogin: ptr("yes")}}, "weakens"},
		"public rule":  {nil, Change{Firewall: &firewall.Settings{Rules: &[]firewall.Rule{{ID: "db", Action: "allow", Protocol: "tcp", Port: 5432}}}}, "weakens"},
	} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t, nil)
			if c.prepare != nil {
				c.prepare(r)
			}
			before := map[string]string{}
			for k, v := range r.m.Files {
				before[k] = v
			}
			r.want(c.code, r.send(r.command(ActionApply, &c.change)))
			for k, v := range r.m.Files {
				if !strings.Contains(k, "orbit-helper") && before[k] != v {
					t.Fatalf("%s was changed", k)
				}
			}
		})
	}
}

func TestFirewallRulesAndRollback(t *testing.T) {
	r := newRig(t, nil)
	r.m.rules = []string{"ufw allow 8080/tcp"}
	r.m.Files["/etc/ufw/user.rules"] = "ufw allow 8080/tcp"
	tailnet := []firewall.Rule{{ID: "ssh", Action: "allow", Protocol: "tcp", Port: 22, Interface: "tailscale0"}, {ID: "web", Action: "allow", Protocol: "tcp", Port: 80, PortEnd: 90, Source: "192.168.1.0/24"}}
	on := &Change{Firewall: &firewall.Settings{Enabled: ptr(true), DefaultInbound: "deny", Rules: &tailnet}}
	res := r.want("", r.send(r.command(ActionApply, on)))
	if len(r.m.rules) != 3 || r.m.rules[1] != "ufw allow in on tailscale0 from any to any port 22 proto tcp comment orbit:ssh" || len(res.Status.Firewall.Rules) != 2 || len(res.Status.Firewall.Foreign) != 1 {
		t.Fatalf("%q %+v", r.m.rules, res.Status.Firewall)
	}
	r.want("", r.send(r.command(ActionKeep, nil)))

	fewer := tailnet[:1]
	r.want("", r.send(r.command(ActionApply, &Change{Firewall: &firewall.Settings{Rules: &fewer}})))
	if len(r.m.rules) != 2 || r.m.rules[0] != "ufw allow 8080/tcp" {
		t.Fatalf("%q", r.m.rules)
	}
	res = r.want("", r.send(r.command(ActionRollback, nil)))
	if len(res.Status.Firewall.Rules) != 2 || !*res.Status.Firewall.Enabled {
		t.Fatalf("%+v", res.Status.Firewall)
	}
}

func TestOnlySignedFreshCommandsForThisDevice(t *testing.T) {
	r := newRig(t, nil)
	good := r.command(ActionPlan, sshOff())
	env, _ := Seal(r.key, good)
	ctx := context.Background()

	_, stranger, _ := ed25519.GenerateKey(nil)
	forged, _ := Seal(stranger, good)
	r.want("bad_signature", r.e.Handle(ctx, forged))
	changed := env
	raw, _ := base64.StdEncoding.DecodeString(env.Payload)
	changed.Payload = base64.StdEncoding.EncodeToString([]byte(strings.Replace(string(raw), "false", "true ", 1)))
	r.want("bad_signature", r.e.Handle(ctx, changed))
	// The same key must not vouch for another kind of message.
	plain := Envelope{env.Payload, base64.StdEncoding.EncodeToString(ed25519.Sign(r.key, raw))}
	r.want("bad_signature", r.e.Handle(ctx, plain))

	r.want("", r.e.Handle(ctx, env))
	r.want("replayed", r.e.Handle(ctx, env))
	r.boot()
	r.want("replayed", r.e.Handle(ctx, env)) // also after a restart

	other := r.command(ActionPlan, sshOff())
	other.DeviceID = "dev_2"
	r.want("wrong_device", r.send(other))
	old := r.command(ActionPlan, sshOff())
	old.IssuedAt = r.clock.Add(-time.Hour)
	r.want("expired", r.send(old))
	r.want("bad_command", r.send(r.command("shell", nil)))

	// Fields the helper does not know are refused, not ignored.
	extra := []byte(strings.Replace(string(raw), `"v":1`, `"v":1,"run":"id"`, 1))
	sig := ed25519.Sign(r.key, append([]byte(signingContext), extra...))
	r.want("bad_command", r.e.Handle(ctx, Envelope{base64.StdEncoding.EncodeToString(extra), base64.StdEncoding.EncodeToString(sig)}))
}

func TestLocalPolicyWins(t *testing.T) {
	r := newRig(t, func(c *Config) { c.Allow = []string{"firewall"} })
	r.want("not_allowed", r.send(r.command(ActionApply, sshOff())))

	r = newRig(t, func(c *Config) { c.AllowWeaken = true })
	r.want("", r.send(r.command(ActionApply, &Change{SSH: &sshconf.Settings{RootLogin: ptr("yes")}})))
	r.want("", r.send(r.command(ActionDisable, nil)))
	if r.passwordLogin() != true || r.m.Files[dropIn] != "" {
		t.Fatal("turning the helper off must undo what is unconfirmed")
	}
	r.want("disabled", r.send(r.command(ActionApply, sshOff())))
	if saved, err := LoadConfig(r.m, "/etc/orbit-helper/config.json"); err != nil || !saved.Disabled {
		t.Fatal(saved, err)
	}
}

func TestRestoreFromBackup(t *testing.T) {
	r := newRig(t, func(c *Config) { c.AllowWeaken = true })
	r.want("", r.send(r.command(ActionApply, sshOff())))
	r.want("", r.send(r.command(ActionKeep, nil)))
	back := r.command(ActionRestore, nil)
	back.BackupID = r.e.st.Backups[0].ID
	r.want("", r.send(back))
	if !r.passwordLogin() {
		t.Fatal("not restored")
	}
	r.e.expire("chg_1")
	if r.passwordLogin() {
		t.Fatal("an unconfirmed restore must be undone too")
	}
	missing := r.command(ActionRestore, nil)
	missing.BackupID = "../../etc"
	if res := r.send(missing); res.OK {
		t.Fatal("a path was accepted as a backup")
	}
	// At the device itself no permission of the dashboard is needed.
	r.e.cfg.AllowWeaken = false
	if err := r.e.LocalRestore(context.Background(), r.e.st.Backups[0].ID); err != nil || !r.passwordLogin() {
		t.Fatal(err)
	}
}

func TestApplyByHand(t *testing.T) {
	r := newRig(t, nil)
	env, _ := Seal(r.key, r.command(ActionApply, sshOff()))
	ctx := context.Background()
	if err := r.e.Once(ctx, env, func(Plan) bool { return false }); err == nil || !r.passwordLogin() {
		t.Fatal("applied without consent")
	}
	if err := r.e.Once(ctx, env, func(p Plan) bool { return len(p.Steps) == 1 }); err != nil || r.passwordLogin() {
		t.Fatal(err)
	}
	if kept, err := r.e.Finish(ctx, false); kept || err != nil || !r.passwordLogin() {
		t.Fatal(kept, err)
	}
	if err := r.e.Once(ctx, env, func(Plan) bool { return true }); err != nil {
		t.Fatal(err)
	}
	if kept, err := r.e.Finish(ctx, true); !kept || err != nil || r.passwordLogin() {
		t.Fatal(kept, err)
	}
}

func TestStateHoldsNoSecretsAndSurvives(t *testing.T) {
	r := newRig(t, nil)
	r.want("", r.send(r.command(ActionApply, sshOff())))
	r.want("", r.send(r.command(ActionKeep, nil)))
	r.boot()
	st := r.e.Status(context.Background())
	if len(st.Backups) != 1 || st.SSH == nil || st.SSH.PasswordAuth {
		t.Fatalf("%+v", st)
	}
	raw, _ := json.Marshal(st)
	if strings.Contains(string(raw), r.config.ServerKey) {
		t.Fatal("status should show the short key only")
	}
}

func TestLoosenedSSHIsMarked(t *testing.T) {
	now := sshconf.Effective{RootLogin: "forced-commands-only", AllowUsers: []string{"ann", "bob"}}
	for name, c := range map[string]struct {
		want    sshconf.Settings
		weakens bool
	}{
		"another user":    {sshconf.Settings{AllowUsers: &[]string{"ann", "eve"}}, true},
		"everybody":       {sshconf.Settings{AllowUsers: &[]string{}}, true},
		"fewer users":     {sshconf.Settings{AllowUsers: &[]string{"ann"}}, false},
		"root with a key": {sshconf.Settings{RootLogin: ptr("prohibit-password")}, true},
		"no root":         {sshconf.Settings{RootLogin: ptr("no")}, false},
	} {
		if steps := sshSteps(now, c.want); len(steps) != 1 || steps[0].Weakens != c.weakens {
			t.Errorf("%s: %+v", name, steps)
		}
	}
	if steps := sshSteps(sshconf.Effective{RootLogin: "no"}, sshconf.Settings{AllowUsers: &[]string{"ann"}}); steps[0].Weakens {
		t.Error("a first list only narrows")
	}
}

// Whoever has the server must not be able to push real changes out of the log.
func TestLogKeepsRealChanges(t *testing.T) {
	r := newRig(t, nil)
	cmd := r.command(ActionPlan, nil)
	cmd.Actor = strings.Repeat("x", maxActor+1)
	r.want("bad_command", r.send(cmd))
	r.e.log(logEntry{Action: ActionApply, ChangeID: "chg_real", Outcome: "ok"})
	filler := logEntry{Action: ActionPlan, Outcome: "ok", Detail: strings.Repeat("x", 1<<20)}
	for range 14 {
		r.e.log(filler)
		filler.Action, filler.Outcome = ActionApply, "refused"
	}
	log := r.m.Files[r.dirs.Log]
	if !strings.Contains(log, "chg_real") || len(log) > maxLogBytes+2<<20 {
		t.Fatalf("the change is gone from the log (%d bytes)", len(log))
	}
}

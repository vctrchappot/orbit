package security

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

var now = time.Date(2026, 5, 1, 10, 0, 0, 0, time.UTC)

func safe() Report {
	return Report{OS: "linux", SSH: &SSH{Installed: true, Running: true, Config: &SSHConfig{PubkeyAuth: true, RootLogin: "no", Ports: []int{22}, MaxAuthTries: 6}},
		Firewall: &FirewallState{Engine: "ufw", Enabled: ptr(true), DefaultInbound: "deny", Complete: true, Features: []string{"enable", "default", "rules", "interface"}},
		Updates:  &Updates{Security: ptr(0), Automatic: ptr(true)}, Protection: Protection{DiskEncryption: ptr(true)}}
}

func ids(r Rating) []string {
	out := []string{}
	for _, f := range r.Findings {
		out = append(out, f.ID+":"+f.Severity)
	}
	return out
}

func TestScoreHasReasons(t *testing.T) {
	if r := Rate(safe(), now); r.Score != 100 || r.Grade != "good" || len(r.Findings) != 0 {
		t.Fatalf("%+v", r)
	}
	r := safe()
	r.SSH.Config.PasswordAuth = true
	r.Ports = []Port{{Port: 22, Scope: "any"}, {Port: 6379, Scope: "any", Process: "redis"}, {Port: 5432, Scope: "loopback"}}
	got := Rate(r, now)
	if !slices.Equal(ids(got), []string{"ssh-password:high"}) || got.Score != 80 || got.Grade != "fair" {
		t.Fatalf("%v %d", ids(got), got.Score)
	}
	// The same device without its firewall and with a public address.
	r.Firewall.Enabled, r.PublicIP = ptr(false), true
	got = Rate(r, now)
	if !slices.Equal(ids(got), []string{"ssh-password:critical", "port-6379:critical", "firewall-off:high"}) || got.Grade != "at_risk" || got.Score != 0 {
		t.Fatalf("%v %d", ids(got), got.Score)
	}
	fix := got.Findings[2].Fix.Firewall
	if fix.DefaultInbound != "deny" || len(*fix.Rules) != 1 || (*fix.Rules)[0].Port != 22 {
		t.Fatalf("turning the firewall on must keep SSH open: %+v", fix)
	}
}

func TestUnknownIsNotRated(t *testing.T) {
	r := Rate(Report{OS: "darwin", Unknown: map[string]string{"firewall": "No access.", "ssh": "No access."}}, now)
	if r.Score != 100 || len(r.Unchecked) != 2 {
		t.Fatalf("%+v", r)
	}
	// A server that is installed but does not run is no risk.
	off := safe()
	off.SSH.Running, off.SSH.Config.PasswordAuth = false, true
	if r := Rate(off, now); len(r.Findings) != 0 {
		t.Fatal(ids(r))
	}
}

func TestAllowedPortsAreRatedBehindAFirewall(t *testing.T) {
	r := safe()
	r.Ports = []Port{{Port: 5432, Scope: "any"}}
	r.Firewall.Foreign = []string{"allow 5432/tcp"}
	if got := ids(Rate(r, now)); !slices.Equal(got, []string{"port-5432:medium"}) {
		t.Fatal(got)
	}
	r.Firewall.Foreign = nil
	r.Firewall.Rules = []Rule{{Action: "allow", Protocol: "tcp", Port: 5432, Source: "100.64.0.0/10"}}
	if got := ids(Rate(r, now)); len(got) != 0 {
		t.Fatal("open to the tailnet only", got)
	}
}

func TestDriftAndFix(t *testing.T) {
	r := safe()
	r.SSH.Config.PasswordAuth, r.Firewall.Enabled = true, ptr(false)
	strict := BuiltIn()[1]
	steps, fix := Compare(strict.Settings, r)
	names := []string{}
	for _, s := range steps {
		names = append(names, s.Setting+"="+s.To)
	}
	if !slices.Equal(names, []string{"Password login=off", "Login attempts per connection=3", "Firewall=on"}) {
		t.Fatal(names)
	}
	if fix.SSH.RootLogin != nil || *fix.SSH.PasswordAuth || !*fix.Firewall.Enabled || fix.Firewall.Stealth != nil {
		t.Fatalf("only differences belong into the fix: %+v", fix)
	}
	if err := fix.Validate(); err != nil {
		t.Fatal(err)
	}
	if steps, fix := Compare(strict.Settings, Report{OS: "windows"}); len(steps) != 0 || !fix.Empty() {
		t.Fatal("made up a difference", steps)
	}
}

func TestValidate(t *testing.T) {
	for name, c := range map[string]Change{
		"empty":      {},
		"empty part": {SSH: &SSHSettings{}},
		"root":       {SSH: &SSHSettings{RootLogin: ptr("no\nPort 1")}},
		"user":       {SSH: &SSHSettings{AllowUsers: &[]string{"ann bob"}}},
		"both off":   {SSH: &SSHSettings{PasswordAuth: ptr(false), PubkeyAuth: ptr(false)}},
		"network":    {Firewall: &FirewallSettings{Rules: &[]Rule{{Action: "allow", Protocol: "tcp", Port: 1, Source: "10.0.0.1/8"}}}},
	} {
		if c.Validate() == nil {
			t.Errorf("%s was accepted", name)
		}
	}
}

func TestSignerKeepsItsKey(t *testing.T) {
	path := filepath.Join(t.TempDir(), "keys", "helper.key")
	a, err := LoadSigner(path)
	if err != nil {
		t.Fatal(err)
	}
	b, err := LoadSigner(path)
	if err != nil || a.PublicKey() != b.PublicKey() {
		t.Fatal(err)
	}
	if st, _ := os.Stat(path); st.Mode().Perm() != 0o600 {
		t.Fatal(st.Mode())
	}
	if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadSigner(path); err == nil {
		t.Fatal("a damaged key must not be replaced silently")
	}
}

// The agent's tests open the same file, so both sides agree on every field.
func TestContractWithTheHelper(t *testing.T) {
	s := NewSigner(bytes.Repeat([]byte{7}, 32))
	rules := []Rule{{ID: "ssh", Action: "allow", Protocol: "tcp", Port: 22, PortEnd: 23, Source: "100.64.0.0/10", Interface: "tailscale0", Label: "SSH"}}
	env, err := s.Seal(Command{DeviceID: "dev_1", Nonce: strings.Repeat("a", 32), IssuedAt: now, Action: ActionApply, ChangeID: "chg_1", BackupID: "b1", KeepAfter: 300, Actor: "ann@example.com",
		Change: &Change{
			SSH:      &SSHSettings{PasswordAuth: ptr(false), RootLogin: ptr("no"), PubkeyAuth: ptr(true), Ports: []int{22, 2222}, AllowUsers: &[]string{"ann"}, MaxAuthTries: ptr(3), X11Forwarding: ptr(false)},
			Firewall: &FirewallSettings{Enabled: ptr(true), DefaultInbound: "deny", Stealth: ptr(true), Rules: &rules},
		}})
	if err != nil {
		t.Fatal(err)
	}
	payload, _ := base64.StdEncoding.DecodeString(env.Payload)
	got, _ := json.MarshalIndent(map[string]any{
		"about":      "One signed helper command. The test key is the byte 7 repeated 32 times.",
		"public_key": s.PublicKey(), "envelope": env, "payload": json.RawMessage(payload),
	}, "", "  ")
	got = append(got, '\n')
	path := "../../../../contracts/helper-command.json"
	if os.Getenv("UPDATE_CONTRACT") != "" {
		if err := os.WriteFile(path, got, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Skip("contracts are not part of this checkout")
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("contracts/helper-command.json is out of date:\n%s", got)
	}
}

// The helper on the device marks the same steps; it has the last word.
func TestLoosenedSettingsAreMarked(t *testing.T) {
	r := Report{OS: "linux", SSH: &SSH{Installed: true, Config: &SSHConfig{RootLogin: "forced-commands-only", AllowUsers: []string{"ann", "bob"}}},
		Firewall: &FirewallState{Complete: true, Features: []string{"rules"}}}
	rule := func(iface, source string) Change {
		return Change{Firewall: &FirewallSettings{Rules: &[]Rule{{Action: "allow", Protocol: "tcp", Port: 22, Interface: iface, Source: source}}}}
	}
	for name, c := range map[string]struct {
		want    Change
		weakens bool
	}{
		"another user":     {Change{SSH: &SSHSettings{AllowUsers: &[]string{"ann", "eve"}}}, true},
		"fewer users":      {Change{SSH: &SSHSettings{AllowUsers: &[]string{"ann"}}}, false},
		"root with a key":  {Change{SSH: &SSHSettings{RootLogin: ptr("prohibit-password")}}, true},
		"a rule for all":   {rule("", ""), true},
		"a public adapter": {rule("eth0", ""), true},
		"a public network": {rule("", "8.8.8.0/24"), true},
		"the tailnet":      {rule("tailscale0", ""), false},
		"the home network": {rule("eth0", "192.168.1.0/24"), false},
	} {
		if steps, _ := Compare(c.want, r); len(steps) != 1 || steps[0].Weakens != c.weakens {
			t.Errorf("%s: %+v", name, steps)
		}
	}
}

package firewall

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/vctr/compute-hub/services/agent/internal/host"
)

func TestRulesAreChecked(t *testing.T) {
	all := []string{"enable", "default", "rules", "interface"}
	ok := Rule{ID: "a", Action: "allow", Protocol: "tcp", Port: 22}
	for name, change := range map[string]func(*Rule){
		"id":        func(r *Rule) { r.ID = "a; rm" },
		"action":    func(r *Rule) { r.Action = "log" },
		"protocol":  func(r *Rule) { r.Protocol = "any" },
		"port":      func(r *Rule) { r.Port = 0 },
		"range":     func(r *Rule) { r.PortEnd = 3 },
		"source":    func(r *Rule) { r.Source = "home.example.com" },
		"interface": func(r *Rule) { r.Interface = "eth0 from any" },
	} {
		r := ok
		change(&r)
		if err := (Settings{Rules: &[]Rule{r}}).Validate(all); err == nil {
			t.Errorf("%s: accepted %+v", name, r)
		}
	}
	if err := (Settings{Rules: &[]Rule{ok}}).Validate(all); err != nil {
		t.Error(err)
	}
	if err := (Settings{Rules: &[]Rule{ok, ok}}).Validate(all); err == nil {
		t.Error("the same id twice was accepted")
	}
	if err := (Settings{Rules: &[]Rule{ok}}).Validate([]string{"enable"}); err == nil {
		t.Error("rules on a firewall without rules were accepted")
	}
}

func TestPublicRules(t *testing.T) {
	for want, rules := range map[bool][]Rule{
		true:  {{Action: "allow"}, {Action: "allow", Source: "0.0.0.0/0"}, {Action: "allow", Source: "203.0.113.0/24"}},
		false: {{Action: "deny"}, {Action: "allow", Source: "192.168.1.0/24"}, {Action: "allow", Source: "100.64.0.0/10"}, {Action: "allow", Interface: "tailscale0"}, {Action: "allow", Source: "fd7a:115c:a1e0::/48"}},
	} {
		for _, r := range rules {
			if r.Public() != want {
				t.Errorf("%+v public = %v", r, !want)
			}
		}
	}
}

func TestDetect(t *testing.T) {
	for want, f := range map[string]*host.Fake{
		"ufw":       {System: "linux", Files: map[string]string{"/usr/sbin/ufw": "", "/usr/bin/firewall-cmd": ""}},
		"firewalld": {System: "linux", Files: map[string]string{"/usr/bin/firewall-cmd": ""}},
		"":          {System: "linux", Files: map[string]string{}},
	} {
		got := ""
		if e := Detect(f); e != nil {
			got = e.Name()
		}
		if got != want {
			t.Errorf("found %q, want %q", got, want)
		}
	}
}

func TestFirewalldKeepsForeignRules(t *testing.T) {
	f := &host.Fake{System: "linux", Files: map[string]string{"/usr/bin/firewall-cmd": ""}}
	f.Commands = func(line string) (string, error) {
		switch {
		case strings.HasSuffix(line, "is-active firewalld"):
			return "active\n", nil
		case strings.HasSuffix(line, "--list-all"):
			return "public (active)\n  target: default\n  services: cockpit ssh\n  ports: 8080/tcp\n  rich rules: \n\trule family=\"ipv4\" port port=\"53\" protocol=\"udp\" accept\n", nil
		}
		return "", nil
	}
	e := Detect(f)
	st := e.Read(context.Background())
	if !*st.Enabled || !st.Complete || len(st.Foreign) != 4 || !st.Admits(22) || st.Admits(9999) {
		t.Fatalf("%+v", st)
	}
	old := Rule{ID: "old", Action: "allow", Protocol: "tcp", Port: 80, Source: "10.0.0.0/8"}
	rules := []Rule{{ID: "new", Action: "deny", Protocol: "udp", Port: 5353}}
	if err := e.Apply(context.Background(), Settings{Rules: &rules}, []Rule{old}); err != nil {
		t.Fatal(err)
	}
	ran := strings.Join(f.Ran, "\n")
	if strings.Count(ran, "--add-rich-rule") != 2 || strings.Count(ran, "--remove-rich-rule") != 1 || !strings.Contains(ran, "--reload") {
		t.Fatal(ran)
	}
}

func TestDesktopFirewalls(t *testing.T) {
	mac := &host.Fake{System: "darwin", Files: map[string]string{"/usr/libexec/ApplicationFirewall/socketfilterfw": ""}}
	mac.Commands = func(line string) (string, error) {
		if strings.Contains(line, "--getglobalstate") {
			return "Firewall is enabled. (State = 1)", nil
		}
		if strings.Contains(line, "--getstealthmode") {
			return "Firewall stealth mode is off", nil
		}
		return "", nil
	}
	e := Detect(mac)
	if e == nil {
		t.Fatal("macOS firewall not found")
	}
	st := e.Read(context.Background())
	if st.Enabled == nil || !*st.Enabled || st.Stealth == nil || *st.Stealth || slices.Contains(st.Features, "rules") {
		t.Fatalf("%+v", st)
	}
	mac.Commands = func(string) (string, error) { return "", errors.New("no") }
	if st := e.Read(context.Background()); st.Enabled != nil {
		t.Fatal("an unreadable firewall must stay unknown")
	}
}

// An adapter other than Tailscale's says nothing about who is behind it.
func TestInterfaceDoesNotHideAPublicRule(t *testing.T) {
	for name, want := range map[string]bool{"tailscale0": false, "Tailscale": false, "eth0": true, "Ethernet": true, "tailscale-guest": true} {
		if (Rule{Action: "allow", Protocol: "tcp", Port: 22, Interface: name}).Public() != want {
			t.Errorf("%s: want %v", name, want)
		}
	}
	if (Rule{Action: "allow", Protocol: "tcp", Port: 22, Interface: "eth0", Source: "192.168.1.0/24"}).Public() {
		t.Error("a home network is not the whole world")
	}
}

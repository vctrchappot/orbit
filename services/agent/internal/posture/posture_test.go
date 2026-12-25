package posture

import (
	"context"
	"errors"
	"net/netip"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/vctr/compute-hub/services/agent/internal/helper"
	"github.com/vctr/compute-hub/services/agent/internal/host"
	"github.com/vctr/compute-hub/services/agent/internal/sshconf"
)

func TestPorts(t *testing.T) {
	got := tidy(parseSS(`LISTEN 0      128          0.0.0.0:22        0.0.0.0:*    users:(("sshd",pid=812,fd=3))
LISTEN 0      128             [::]:22           [::]:*
LISTEN 0      4096   127.0.0.53%lo:53        0.0.0.0:*
LISTEN 0      4096   100.101.102.103:443     0.0.0.0:*
LISTEN 0      4096               *:9000            *:*    users:(("node",pid=1,fd=1))
LISTEN 0      4096   [2001:db8::1]:8080         [::]:*`))
	want := []Port{
		{22, "*", "any", "sshd"}, {53, "127.0.0.53", "loopback", ""}, {443, "100.101.102.103", "tailnet", ""},
		{8080, "2001:db8::1", "public", ""}, {9000, "*", "any", "node"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("ss: %+v", got)
	}
	names := parseLsof("p1\ncControlCenter\nf9\nn*:7000\np2\ncGoogle\\x20Chrome\nn127.0.0.1:9222\n")
	got = tidy(parseNetstat(`Active Internet connections (including servers)
tcp4       0      0  127.0.0.1.9222         *.*                    LISTEN
tcp46      0      0  *.7000                 *.*                    LISTEN
tcp4       0      0  192.168.1.5.50000      1.2.3.4.443            ESTABLISHED
tcp6       0      0  fe80::1%lo0.631        *.*                    LISTEN
udp4       0      0  *.5353                 *.*`, names))
	want = []Port{{631, "fe80::1", "lan", ""}, {7000, "*", "any", "ControlCenter"}, {9222, "127.0.0.1", "loopback", "Google Chrome"}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("netstat: %+v", got)
	}
}

func TestUpdates(t *testing.T) {
	total, security, items := parseApt(`Reading package lists...
Inst openssl [3.0.1] (3.0.2 Debian-Security:12/stable-security [amd64])
Inst vim [9.0] (9.1 Debian:12.5/stable [amd64])
Conf openssl (3.0.2 Debian-Security:12/stable-security [amd64])`)
	if total != 2 || security != 1 || items[0] != "openssl" {
		t.Error(total, security, items)
	}
	u := parseMacUpdates(`{
    CriticalUpdateInstall = 1;
    LastFullSuccessfulDate = "2026-12-24 08:39:51 +0000";
    RecommendedUpdates =     (
                {
            "Display Name" = "macOS\\U00a027.3.1";
        }
    );
}`)
	if u.Total != 1 || u.Items[0] != "macOS 27.3.1" || !*u.Automatic || u.CheckedAt == nil || u.Security != nil {
		t.Errorf("%+v", u)
	}
}

func TestLoginsAreCountedOnce(t *testing.T) {
	l := parseLogins(`Invalid user admin from 203.0.113.9 port 4000
Failed password for invalid user admin from 203.0.113.9 port 4000 ssh2
Connection closed by invalid user admin 203.0.113.9 port 4000 [preauth]
Connection closed by authenticating user root 203.0.113.9 port 4001 [preauth]
Accepted publickey for ann from 100.64.0.1 port 5000 ssh2
Failed password for ann from 100.64.0.1 port 5001 ssh2
Failed password for ann from 100.64.0.1 port 5001 ssh2`)
	if l.Failed != 4 || len(l.Sources) != 3 || l.Sources[0] != (LoginSource{"100.64.0.1", "ann", 2}) {
		t.Errorf("%+v", l)
	}
}

func TestAccountsAndSessions(t *testing.T) {
	a := parseAccounts("root:x:0:0::/root:/bin/bash\ndaemon:x:1:1::/:/usr/sbin/nologin\nann:x:1000:1000::/home/ann:/bin/zsh\nbob:x:1001:1001::/home/bob:/bin/bash\nnobody:x:65534:65534::/:/bin/sh\n", "sudo:x:27:ann\nusers:x:100:bob\n")
	if !reflect.DeepEqual(a, []Account{{"root", true}, {"ann", true}, {"bob", false}}) {
		t.Errorf("%+v", a)
	}
	s := parseWho("ann      pts/0        2026-12-20 10:01 (100.64.0.7)\nann   console  Dec 20 10:01\n")
	if len(s) != 2 || s[0].From != "100.64.0.7" || s[1].From != "" {
		t.Errorf("%+v", s)
	}
}

func TestPrivilegedShowsForeignProgramsOnly(t *testing.T) {
	p := parsePrivileged("1 0 0 /usr/lib/systemd/systemd\n2 0 0 [kthreadd]\n9 2 0 [rcu]\n50 1 0 /opt/vendor/agent --x\n51 1 0 sshd: listener\n60 1 1000 /home/ann/x\n", "linux")
	if p.Total != 3 || !reflect.DeepEqual(p.Other, []string{"/opt/vendor/agent"}) {
		t.Errorf("%+v", p)
	}
}

func TestTailscale(t *testing.T) {
	ts, err := parseTailscale(`{"Version":"1.90.1-tabc","BackendState":"Running","Self":{"DNSName":"box.example.ts.net.","KeyExpiry":"2027-01-01T00:00:00Z"},
"Peer":{"a":{"HostName":"b","OS":"linux","Online":false},"c":{"DNSName":"phone.example.ts.net.","OS":"iOS","Online":true,"Active":true,"Relay":"fra"}},"Health":null}`)
	if err != nil || ts.Name != "box" || ts.Version != "1.90.1" || ts.Peers[0] != (Peer{"phone", "iOS", true, "relayed"}) || ts.KeyExpiry == nil {
		t.Errorf("%+v %v", ts, err)
	}
	served, funnel := parseServe(`{"TCP":{"443":{"HTTPS":true},"8443":{"HTTPS":true},"2222":{"TCPForward":"127.0.0.1:22"}},"Web":{"box.x.ts.net:443":{"Handlers":{"/":{"Proxy":"http://127.0.0.1:3000"}}},"box.x.ts.net:8443":{"Handlers":{"/":{"Proxy":"http://127.0.0.1:9000"}}}},"AllowFunnel":{"box.x.ts.net:8443":true}}`)
	if strings.Join(served, ",") != "2222 → 127.0.0.1:22,443 → http://127.0.0.1:3000" || strings.Join(funnel, ",") != "8443 → http://127.0.0.1:9000" {
		t.Error(served, funnel)
	}
}

func collector(f *host.Fake) *Collector {
	return &Collector{Sys: f, Home: "/home/ann", User: "ann", Now: time.Now,
		Addrs:  func() []netip.Addr { return []netip.Addr{netip.MustParseAddr("192.168.1.2")} },
		Dial:   func(context.Context, int) bool { return true },
		Helper: func(context.Context) (helper.Response, error) { return helper.Response{}, helper.ErrNotInstalled }}
}

func TestNothingIsMadeUp(t *testing.T) {
	// A machine where every command fails and no file can be read.
	for _, goos := range []string{"linux", "darwin", "windows"} {
		f := &host.Fake{System: goos, Files: map[string]string{"/usr/sbin/sshd": "", "/usr/sbin/ufw": "", "/usr/bin/apt-get": ""},
			Commands: func(string) (string, error) { return "", errors.New("denied") }}
		r := collector(f).Collect(context.Background())
		for _, part := range []string{"firewall", "ports", "updates", "accounts", "privileged"} {
			if r.Unknown[part] == "" {
				t.Errorf("%s: %s should be unknown", goos, part)
			}
		}
		if r.Firewall != nil || r.Updates != nil || r.Protection != (Protection{}) || r.PublicIP || r.Helper.Installed {
			t.Errorf("%s: %+v", goos, r)
		}
	}
}

func TestHelperKnowsBetter(t *testing.T) {
	f := &host.Fake{System: "linux", Files: map[string]string{"/usr/sbin/sshd": ""}}
	c := collector(f)
	if r := c.Collect(context.Background()); r.Unknown["ssh"] == "" || r.SSH.Config != nil || !r.SSH.Running {
		t.Fatalf("%+v", r.SSH)
	}
	c.Helper = func(context.Context) (helper.Response, error) {
		return helper.Response{OK: true, Status: &helper.Status{Version: "1", SSH: &sshconf.Effective{Ports: []int{22}}}}, nil
	}
	if r := c.Collect(context.Background()); r.Unknown["ssh"] != "" || r.SSH.Config == nil || !r.Helper.Installed {
		t.Fatalf("%+v", r)
	}
}

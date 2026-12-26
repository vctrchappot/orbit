package services

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
)

func block(pairs ...string) string {
	v := map[string]string{"LoadState": "loaded", "ActiveState": "active", "SubState": "running", "Type": "simple", "UnitFileState": "enabled",
		"MemoryCurrent": "[not set]", "ActiveEnterTimestamp": "Sat 2026-12-26 11:09:31 UTC", "FragmentPath": "/etc/systemd/system/x.service"}
	for _, p := range pairs {
		k, val, _ := strings.Cut(p, "=")
		v[k] = val
	}
	out := ""
	for k, val := range v {
		out += k + "=" + val + "\n"
	}
	return out
}

func TestParseUnits(t *testing.T) {
	out := strings.Join([]string{
		block("Id=panel.service", "Description=Panel", "MemoryCurrent=493674496"),
		block("Id=nginx.service", "Description=A web server", "FragmentPath=/usr/lib/systemd/system/nginx.service", "MemoryCurrent=18446744073709551615"),
		block("Id=done.service", "Type=oneshot", "SubState=exited"),
		block("Id=nightly.service", "Type=oneshot", "ActiveState=failed", "FragmentPath=/usr/lib/systemd/system/nightly.service"),
		block("Id=loop.service", "ActiveState=activating", "SubState=auto-restart"),
		block("Id=off.service", "ActiveState=inactive"),
		block("Id=unused.service", "ActiveState=inactive", "UnitFileState=disabled"),
		block("Id=missing.service", "LoadState=not-found"),
		block("Id=user@1001.service", "FragmentPath=/usr/lib/systemd/system/user@.service"),
		block("Id=orbit-helper.service", "Description=Orbit helper"),
	}, "\n")
	got := map[string]Unit{}
	for _, u := range parseUnits(out, false) {
		got[u.ID] = u
	}
	want := map[string]struct {
		state string
		main  bool
	}{
		"panel.service": {StatusRunning, true}, "nginx.service": {StatusRunning, false}, "nightly.service": {StateFailed, true},
		"loop.service": {StateFailed, true}, "off.service": {StatusStopped, true}, "orbit-helper.service": {StatusRunning, false},
	}
	if len(got) != len(want) {
		t.Fatalf("got %+v", got)
	}
	for id, w := range want {
		if u := got[id]; u.State != w.state || u.Main != w.main {
			t.Errorf("%s: %+v", id, u)
		}
	}
	if u := got["panel.service"]; u.MemoryBytes != 493674496 || u.Since != "2026-12-26T11:09:31Z" || u.Name != "Panel" {
		t.Errorf("%+v", u)
	}
	if u := got["nginx.service"]; u.MemoryBytes != 0 {
		t.Errorf("counted memory that is not known: %+v", u)
	}
	if u := got["loop.service"]; u.Name != "loop" || u.Since != "" {
		t.Errorf("%+v", u)
	}
}

const listeners = `LISTEN 0      4096   100.64.0.1%tailscale0:56830 0.0.0.0:* ino:20600 sk:2 cgroup:/system.slice/tailscaled.service <->
LISTEN 0      511    0.0.0.0:8090  0.0.0.0:* uid:999 ino:525441 sk:7001 cgroup:/system.slice/panel.service <->
LISTEN 0      511    127.0.0.1:9000  0.0.0.0:* uid:999 ino:1 sk:1 cgroup:/system.slice/panel.service <->
LISTEN 0      50     *:25565  *:* uid:998 ino:2 sk:2 cgroup:/system.slice/panel-runtime.service/server-ab12 v6only:0 <->
LISTEN 0      511    127.0.0.1:80  0.0.0.0:* ino:3 sk:3 cgroup:/system.slice/nginx.service <->
LISTEN 0      511    [::]:80  [::]:* ino:4 sk:4 cgroup:/system.slice/nginx.service v6only:1 <->
LISTEN 0      511    [::1]:7000  [::]:* uid:1000 ino:5 sk:5 cgroup:/user.slice/user-1000.slice/user@1000.service/app.slice/notes.service <->
LISTEN 0      511    127.0.0.1:7001  0.0.0.0:* uid:1001 ino:6 sk:6 cgroup:/user.slice/user-1001.slice/user@1001.service/app.slice/other.service <->
LISTEN 0      4096   0.0.0.0:22  0.0.0.0:* ino:7 sk:7 cgroup:/system.slice/ssh.socket <->
LISTEN 0      4096   0.0.0.0:23  0.0.0.0:* ino:8 sk:8 <->
nonsense`

func TestParseListeners(t *testing.T) {
	got := parseListeners(listeners, 1000)
	want := map[string][]Port{
		"false/tailscaled.service":    {{Port: 56830}},
		"false/panel.service":         {{Port: 8090}, {Port: 9000, Local: true}},
		"false/panel-runtime.service": {{Port: 25565}},
		"false/nginx.service":         {{Port: 80}},
		"true/notes.service":          {{Port: 7000, Local: true}},
	}
	if len(got) != len(want) {
		t.Errorf("got %+v", got)
	}
	for key, ports := range want {
		if len(got[key]) != len(ports) {
			t.Errorf("%s: %+v", key, got[key])
			continue
		}
		for i := range ports {
			if got[key][i] != ports[i] {
				t.Errorf("%s: %+v", key, got[key])
			}
		}
	}
}

func TestJoinUnits(t *testing.T) {
	units := []Unit{
		{ID: "tailscaled.service", Name: "Tailscale"}, {ID: "nginx.service", Name: "nginx"}, {ID: "cron.service", Name: "Cron"},
		{ID: "panel.service", Name: "Panel", Main: true}, {ID: "grafana.service", Name: "Grafana"}, {ID: "notes.service", Name: "Notes", User: true, Main: true},
	}
	ports := parseListeners(listeners, 1000)
	ports["false/grafana.service"] = []Port{{Port: 3000}}
	got := joinUnits(units, ports, []string{"notes.service"}, []int{3000})
	order := []string{}
	for _, u := range got {
		order = append(order, u.ID+strconv.FormatBool(u.Main))
	}
	if s := strings.Join(order, " "); s != "nginx.servicetrue panel.servicetrue cron.servicefalse grafana.servicefalse notes.servicefalse tailscaled.servicefalse" {
		t.Error(s)
	}
}

func TestParseTitle(t *testing.T) {
	for body, want := range map[string]string{
		"<html><TITLE data-x=1>\n Fish &amp;\n Chips </TITLE>": "Fish & Chips",
		"no title":        "",
		"<title></title>": "",
		"<title>" + strings.Repeat("ä", 90) + "</title>": strings.Repeat("ä", 60),
	} {
		if got := parseTitle(body); got != want {
			t.Errorf("%q: %q", body, got)
		}
	}
}

func TestWebsitesAreAskedOncePerStart(t *testing.T) {
	asked := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked++
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte("<title>Panel</title>"))
	}))
	defer srv.Close()
	u, _ := url.Parse(srv.URL)
	port, _ := strconv.Atoi(u.Port())
	p := testProber(t, false, nil)
	since := "a"
	p.units = func(context.Context) ([]Unit, map[string][]Port, bool) {
		return []Unit{{ID: "panel.service", Name: "Panel", State: StatusRunning, Main: true, Since: since}},
			map[string][]Port{"false/panel.service": {{Port: port, Local: true}, {Port: 5432, Local: true}}}, true
	}
	for i, want := range []int{1, 1, 2} {
		if i == 2 {
			since = "b"
		}
		s, ok := p.probeUnits(context.Background(), nil)
		if !ok || len(s.Units) != 1 || len(s.Units[0].Ports) != 2 {
			t.Fatalf("%+v", s)
		}
		for _, port := range s.Units[0].Ports {
			if port.Port == 5432 && port.Web || port.Port != 5432 && (!port.Web || port.Title != "Panel") {
				t.Errorf("%+v", port)
			}
		}
		if asked != want {
			t.Errorf("round %d: asked %d times", i, asked)
		}
	}
}

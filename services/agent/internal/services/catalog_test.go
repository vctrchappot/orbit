package services

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func TestCatalogEntriesAreValid(t *testing.T) {
	seen := map[string]bool{}
	for _, k := range catalog {
		if !appIDRe.MatchString(k.id) || seen[k.id] || k.name == "" {
			t.Errorf("bad or duplicate entry %q", k.id)
		}
		seen[k.id] = true
		if len(k.darwin)+len(k.windows) == 0 && k.unit == "" {
			t.Errorf("%s can never be found", k.id)
		}
	}
}

func TestFirstMatch(t *testing.T) {
	dir := t.TempDir()
	for _, v := range []string{"Tool 4.1", "Tool 4.2"} {
		if err := os.MkdirAll(filepath.Join(dir, v), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, v, "tool.exe"), nil, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	env := func(k string) string {
		if k == "ProgramFiles(x86)" {
			return dir
		}
		return ""
	}
	tail := string(filepath.Separator) + filepath.Join("Tool *", "tool.exe")
	if got := firstMatch([]string{"%MISSING%" + tail, "%ProgramFiles(x86)%" + tail}, env); got != filepath.Join(dir, "Tool 4.2", "tool.exe") {
		t.Fatalf("got %q", got)
	}
	// An unset variable must not turn into a path at the root of the drive.
	if got := expand("%MISSING%"+tail, env); got != "" {
		t.Fatalf("got %q", got)
	}
}

func TestRegisteredAppsWinOverRecognised(t *testing.T) {
	p := testProber(t, true, nil)
	p.recognise = func() []App {
		return []App{{ID: "t3-code", Name: "T3 Code", Path: "/Applications/T3 Code.app"}, {ID: "steam", Name: "Steam", Path: "/x/steam"}}
	}
	p.SetApps([]App{{ID: "mine", Name: "Mine", Path: "/Applications/T3 Code.app/Contents/MacOS/T3 Code"}})
	apps := p.allApps()
	if len(apps) != 2 || apps[0].ID != "mine" || apps[1].ID != "steam" {
		t.Fatalf("got %+v", apps)
	}
	if status, _ := p.Execute(context.Background(), ActionStart, Params{Service: "app", Target: "unknown-app"}); status != "failed" {
		t.Fatal("an unknown program must not start")
	}
	p.allowControl = false
	if status, _ := p.Execute(context.Background(), ActionStart, Params{Service: "app", Target: "steam"}); status != "unsupported" {
		t.Fatal("recognised programs need the opt-in too")
	}
}

func TestRecognisedProgramElsewhere(t *testing.T) {
	a := App{Path: "/Applications/Steam.app", also: []string{"/home/steam_osx"}}
	if !(Process{path: "/home/steam_osx"}).matches(a) || (Process{path: "/home/other"}).matches(a) {
		t.Fatal("only the listed executable belongs to the program")
	}
}

func TestServersAreRecognisedByTheirAnswer(t *testing.T) {
	answers := map[string]string{
		"plex":          `<?xml version="1.0"?><MediaContainer size="0" claimed="1" machineIdentifier="abc" version="1.41.0"></MediaContainer>`,
		"jellyfin":      `{"ServerName":"x","Version":"10.10.3","ProductName":"Jellyfin Server"}`,
		"immich":        `{"res":"pong"}`,
		"homeassistant": `{"name":"Home Assistant","display":"standalone"}`,
		"syncthing":     `{"status":"OK"}`,
		"uptimekuma":    `{"type":"entryPage","entryPage":"dashboard"}`,
		"grafana":       `{"commit":"x","database":"ok","version":"11.3.0"}`,
		"portainer":     `{"Version":"2.21.4","InstanceID":"abc"}`,
		"postgres":      "S",
		"redis":         "+PONG\r\n",
	}
	versions := map[string]string{"plex": "1.41.0", "jellyfin": "10.10.3", "grafana": "11.3.0", "portainer": "2.21.4"}
	if len(answers) != len(servers) {
		t.Fatal("every server needs a sample answer")
	}
	id := regexp.MustCompile(`^[a-z]+$`)
	for _, s := range servers {
		if !id.MatchString(s.id) || !strings.HasPrefix(s.addr, "127.0.0.1:") {
			t.Errorf("%s: %s", s.id, s.addr)
		}
		for from, body := range answers {
			version, ok := s.check(body)
			if ok != (from == s.id) || (ok && version != versions[s.id]) {
				t.Errorf("%s judged the answer of %s: %v %q", s.id, from, ok, version)
			}
		}
		for _, other := range []string{"", "<html>Home Assistant</html>", "HTTP/1.1 400 Bad Request", "null", "[]"} {
			if _, ok := s.check(other); ok {
				t.Errorf("%s accepted %q", s.id, other)
			}
		}
	}
}

func TestServersAppearOnceSeen(t *testing.T) {
	web := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/moved" {
			http.Redirect(w, r, "/api/server/ping", http.StatusFound)
			return
		}
		_, _ = w.Write([]byte(`{"res":"pong"}`))
	}))
	defer web.Close()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			buf := make([]byte, 6)
			_, _ = io.ReadFull(c, buf)
			_, _ = c.Write([]byte("-NOAUTH Authentication required.\r\n"))
			_ = c.Close()
		}
	}()
	p := testProber(t, false, nil)
	for _, s := range servers {
		switch s.id {
		case "immich":
			s.addr = strings.TrimPrefix(web.URL, "http://")
			p.servers = append(p.servers, s)
			s.id, s.path = "moved", "/moved"
		case "redis":
			s.addr = ln.Addr().String()
		default:
			s.addr = "127.0.0.1:1"
		}
		p.servers = append(p.servers, s)
	}
	got := p.probeServers(context.Background())
	if len(got) != 2 || got[0].ID != "immich" || got[1].ID != "redis" || got[1].Status != StatusRunning || len(got[0].Controls) != 0 {
		t.Fatalf("got %+v", got)
	}
	_ = ln.Close()
	got = p.probeServers(context.Background())
	if len(got) != 2 || got[1].Status != StatusStopped {
		t.Fatalf("a server that went quiet must be reported as stopped: %+v", got)
	}
}

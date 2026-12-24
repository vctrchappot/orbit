package services

// Read-only detection of common self-hosted servers. Each one is recognised by
// what it answers on localhost, never by an open port alone, and without
// signing in anywhere.

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"
)

type server struct {
	id, name, addr string
	// path is requested over HTTP; send is written to a plain TCP connection.
	path, send string
	// check decides from the answer whether this is the server, and its version.
	check func(body string) (version string, ok bool)
}

const serverNote = "Read-only: manage it where it is installed, or as a Docker container or registered app."

var plexVersion = regexp.MustCompile(`<MediaContainer[^>]*\bversion="([^"]*)"`)

var servers = []server{
	{id: "plex", name: "Plex", addr: "127.0.0.1:32400", path: "/identity", check: func(b string) (string, bool) {
		m := plexVersion.FindStringSubmatch(b)
		if m == nil || !strings.Contains(b, "machineIdentifier") {
			return "", false
		}
		return m[1], true
	}},
	{id: "jellyfin", name: "Jellyfin", addr: "127.0.0.1:8096", path: "/System/Info/Public", check: func(b string) (string, bool) {
		v := jsonFields(b)
		return v["Version"], strings.HasPrefix(v["ProductName"], "Jellyfin")
	}},
	{id: "immich", name: "Immich", addr: "127.0.0.1:2283", path: "/api/server/ping", check: func(b string) (string, bool) {
		return "", jsonFields(b)["res"] == "pong"
	}},
	{id: "homeassistant", name: "Home Assistant", addr: "127.0.0.1:8123", path: "/manifest.json", check: func(b string) (string, bool) {
		return "", jsonFields(b)["name"] == "Home Assistant"
	}},
	{id: "syncthing", name: "Syncthing", addr: "127.0.0.1:8384", path: "/rest/noauth/health", check: func(b string) (string, bool) {
		return "", jsonFields(b)["status"] == "OK"
	}},
	{id: "uptimekuma", name: "Uptime Kuma", addr: "127.0.0.1:3001", path: "/api/entry-page", check: func(b string) (string, bool) {
		return "", strings.HasPrefix(jsonFields(b)["type"], "entryPage")
	}},
	{id: "grafana", name: "Grafana", addr: "127.0.0.1:3000", path: "/api/health", check: func(b string) (string, bool) {
		v := jsonFields(b)
		return v["version"], v["database"] == "ok" && v["version"] != ""
	}},
	{id: "portainer", name: "Portainer", addr: "127.0.0.1:9000", path: "/api/system/status", check: func(b string) (string, bool) {
		v := jsonFields(b)
		return v["Version"], v["Version"] != "" && v["InstanceID"] != ""
	}},
	// An SSL request is the one message PostgreSQL answers before a login.
	{id: "postgres", name: "PostgreSQL", addr: "127.0.0.1:5432", send: "\x00\x00\x00\x08\x04\xd2\x16\x2f", check: func(b string) (string, bool) {
		return "", b == "S" || b == "N"
	}},
	{id: "redis", name: "Redis", addr: "127.0.0.1:6379", send: "PING\r\n", check: func(b string) (string, bool) {
		return "", strings.HasPrefix(b, "+PONG") || strings.HasPrefix(b, "-NOAUTH") || strings.HasPrefix(b, "-DENIED")
	}},
}

// jsonFields returns the text values of a JSON object.
func jsonFields(body string) map[string]string {
	var raw map[string]any
	_ = json.Unmarshal([]byte(body), &raw)
	out := map[string]string{}
	for k, v := range raw {
		if s, ok := v.(string); ok {
			out[k] = s
		}
	}
	return out
}

// localHTTP never follows a redirect, so a probe cannot leave this device.
var localHTTP = &http.Client{
	Timeout:       2 * time.Second,
	Transport:     &http.Transport{Proxy: nil, DisableKeepAlives: true},
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

func (s server) ask(ctx context.Context) string {
	if s.path != "" {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+s.addr+s.path, nil)
		if err != nil {
			return ""
		}
		res, err := localHTTP.Do(req)
		if err != nil {
			return ""
		}
		defer res.Body.Close()
		if res.StatusCode != http.StatusOK {
			return ""
		}
		b, _ := io.ReadAll(io.LimitReader(res.Body, 64<<10))
		return string(b)
	}
	d := net.Dialer{Timeout: time.Second}
	c, err := d.DialContext(ctx, "tcp", s.addr)
	if err != nil {
		return ""
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(1500 * time.Millisecond))
	if _, err := io.WriteString(c, s.send); err != nil {
		return ""
	}
	buf := make([]byte, 64)
	n, _ := c.Read(buf)
	return string(buf[:n])
}

// probeServers reports the servers that answer. One that answered earlier and
// went quiet is reported as stopped; one never seen is not reported at all.
func (p *Prober) probeServers(ctx context.Context) []Service {
	found := make([]*Service, len(p.servers))
	var wg sync.WaitGroup
	for i, srv := range p.servers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			s := Service{ID: srv.id, Name: srv.name, Endpoint: srv.addr, Status: StatusRunning,
				ControlNote: serverNote, CheckedAt: time.Now().UTC()}
			version, ok := srv.check(srv.ask(ctx))
			if ok {
				s.Version = version
				p.seenServers.Store(srv.id, true)
			} else if _, seen := p.seenServers.Load(srv.id); seen {
				s.Status, s.Detail = StatusStopped, "No longer answers on "+srv.addr
			} else {
				return
			}
			found[i] = &s
		}()
	}
	wg.Wait()
	out := []Service{}
	for _, s := range found {
		if s != nil {
			out = append(out, *s)
		}
	}
	return out
}

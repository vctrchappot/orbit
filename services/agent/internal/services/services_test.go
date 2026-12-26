package services

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

func TestValidateParams(t *testing.T) {
	id := strings.Repeat("a1", 32)
	cases := []struct {
		action string
		p      Params
		ok     bool
	}{
		{ActionStart, Params{Service: "ollama"}, true},
		{ActionRestart, Params{Service: "ollama", Target: "x"}, false},
		{ActionStop, Params{Service: "docker", Target: id}, true},
		{ActionStop, Params{Service: "docker", Target: id[:12]}, true},
		{ActionStop, Params{Service: "docker", Target: "web; rm -rf /"}, false},
		{ActionStop, Params{Service: "docker", Target: "ABCDEF123456"}, false},
		{ActionStart, Params{Service: "sshd"}, false},
		{ActionStart, Params{Service: "sunshine"}, false},
		{ActionModelUnload, Params{Service: "ollama", Target: "llama3.2:3b"}, true},
		{ActionModelUnload, Params{Service: "ollama", Target: "hf.co/org/model:Q4_K_M"}, true},
		{ActionModelUnload, Params{Service: "ollama", Target: "$(reboot)"}, false},
		{ActionModelUnload, Params{Service: "docker", Target: "llama3"}, false},
		{"shutdown", Params{Service: "ollama"}, false},
	}
	for _, c := range cases {
		err := ValidateParams(c.action, c.p)
		if (err == nil) != c.ok {
			t.Errorf("%s %+v: ok=%v err=%v", c.action, c.p, c.ok, err)
		}
	}
}

func TestOllamaAddr(t *testing.T) {
	cases := map[string]string{
		"":                      "127.0.0.1:11434",
		"0.0.0.0":               "127.0.0.1:11434",
		"0.0.0.0:11500":         "127.0.0.1:11500",
		"http://10.0.0.5:8080/": "127.0.0.1:8080",
		"example.com:443":       "127.0.0.1:443",
		"12345":                 "127.0.0.1:12345",
		"[::]:11434":            "127.0.0.1:11434",
	}
	for in, want := range cases {
		if got := OllamaAddr(in); got != want {
			t.Errorf("OllamaAddr(%q)=%s want %s", in, got, want)
		}
	}
}

func TestParseDockerPS(t *testing.T) {
	id1 := strings.Repeat("ab", 32)
	id2 := strings.Repeat("cd", 32)
	out := `{"ID":"` + id1 + `","Names":"ollama-webui","Image":"ghcr.io/open-webui/open-webui:main","State":"running","Status":"Up 3 hours"}
{"ID":"` + id2 + `","Names":"/old,alias","Image":"redis:7","State":"","Status":"Exited (0) 2 days ago"}
{"ID":"not-hex","Names":"bad","Image":"x","State":"running","Status":"Up"}
garbage`
	cs := ParseDockerPS(out)
	if len(cs) != 2 {
		t.Fatalf("want 2 containers, got %+v", cs)
	}
	if cs[0].Name != "ollama-webui" || cs[0].State != "running" {
		t.Fatalf("first wrong: %+v", cs[0])
	}
	if cs[1].Name != "old" || cs[1].State != "exited" {
		t.Fatalf("second wrong (state must be derived): %+v", cs[1])
	}
}

func TestClassifyDockerError(t *testing.T) {
	cases := map[string]string{
		"permission denied while trying to connect to the Docker daemon socket":                             StatusUnknown,
		"Cannot connect to the Docker daemon at unix:///var/run/docker.sock. Is the docker daemon running?": StatusStopped,
		"error during connect: this error may indicate that the docker daemon is not running":               StatusStopped,
		"timed out after 5s": StatusUnknown,
	}
	for msg, want := range cases {
		if got, _ := ClassifyDockerError(msg); got != want {
			t.Errorf("%q: got %s want %s", msg, got, want)
		}
	}
}

func TestSSHVersion(t *testing.T) {
	if v := SSHVersion("SSH-2.0-OpenSSH_9.8 Ubuntu-3\r\n"); v != "OpenSSH_9.8" {
		t.Fatalf("got %q", v)
	}
	if v := SSHVersion("HTTP/1.1 400"); v != "" {
		t.Fatalf("non-ssh banner must give empty version, got %q", v)
	}
}

// fakeOllama emulates /api/version, /api/ps and keep_alive=0 unloads.
type fakeOllama struct {
	mu     sync.Mutex
	models []string
}

func (f *fakeOllama) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/version", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"version":"0.13.5"}`))
	})
	mux.HandleFunc("GET /api/ps", func(w http.ResponseWriter, _ *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		type m struct {
			Name     string `json:"name"`
			Size     int64  `json:"size"`
			SizeVRAM int64  `json:"size_vram"`
		}
		out := struct {
			Models []m `json:"models"`
		}{Models: []m{}}
		for _, n := range f.models {
			out.Models = append(out.Models, m{Name: n, Size: 5 << 30, SizeVRAM: 5 << 30})
		}
		_ = json.NewEncoder(w).Encode(out)
	})
	mux.HandleFunc("POST /api/generate", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Model     string `json:"model"`
			KeepAlive *int   `json:"keep_alive"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		if req.KeepAlive == nil || *req.KeepAlive != 0 {
			http.Error(w, "expected keep_alive 0", http.StatusBadRequest)
			return
		}
		f.mu.Lock()
		out := f.models[:0]
		for _, n := range f.models {
			if n != req.Model {
				out = append(out, n)
			}
		}
		f.models = out
		f.mu.Unlock()
		_, _ = w.Write([]byte(`{"done":true}`))
	})
	return mux
}

func testProber(t *testing.T, allow bool, ollama http.Handler) *Prober {
	t.Helper()
	p := NewProber(allow)
	// What this machine has installed must not decide a test.
	p.servers = nil
	p.recognise = func() []App { return nil }
	p.units = func(context.Context) ([]Unit, map[string][]Port, bool) { return nil, nil, false }
	p.sshAddr = "127.0.0.1:1"      // nothing listens on port 1
	p.sunshineAddr = "127.0.0.1:1" // ditto
	if ollama != nil {
		srv := httptest.NewServer(ollama)
		t.Cleanup(srv.Close)
		p.ollamaAddr = strings.TrimPrefix(srv.URL, "http://")
	} else {
		p.ollamaAddr = "127.0.0.1:1"
	}
	return p
}

func TestProbeOllamaRunning(t *testing.T) {
	f := &fakeOllama{models: []string{"llama3.2:3b"}}
	p := testProber(t, false, f.handler())
	s := p.probeOllama(context.Background())
	if s.Status != StatusRunning || s.Version != "0.13.5" {
		t.Fatalf("unexpected: %+v", s)
	}
	if len(s.Models) != 1 || s.Models[0].Name != "llama3.2:3b" || s.Models[0].VRAMBytes != 5<<30 {
		t.Fatalf("models wrong: %+v", s.Models)
	}
	if len(s.Controls) != 0 {
		t.Fatalf("controls must be empty without --allow-service-control, got %v", s.Controls)
	}
}

func TestExecuteRequiresOptIn(t *testing.T) {
	p := testProber(t, false, nil)
	st, msg := p.Execute(context.Background(), ActionStart, Params{Service: "ollama"})
	if st != "unsupported" || !strings.Contains(msg, "--allow-service-control") {
		t.Fatalf("got %s %q", st, msg)
	}
}

func TestExecuteRejectsInvalidParams(t *testing.T) {
	p := testProber(t, true, nil)
	st, _ := p.Execute(context.Background(), ActionStop, Params{Service: "docker", Target: "x; reboot"})
	if st != "failed" {
		t.Fatalf("invalid target must fail validation, got %s", st)
	}
}

func TestOllamaUnloadVerifiesPostCondition(t *testing.T) {
	f := &fakeOllama{models: []string{"llama3.2:3b", "qwen3:8b"}}
	p := testProber(t, true, f.handler())
	st, msg := p.Execute(context.Background(), ActionModelUnload, Params{Service: "ollama", Target: "qwen3:8b"})
	if st != "succeeded" {
		t.Fatalf("unload failed: %s %s", st, msg)
	}
	if len(f.models) != 1 || f.models[0] != "llama3.2:3b" {
		t.Fatalf("wrong model unloaded: %v", f.models)
	}
	st, msg = p.Execute(context.Background(), ActionModelUnload, Params{Service: "ollama", Target: "not-loaded"})
	if st != "failed" || !strings.Contains(msg, "not currently loaded") {
		t.Fatalf("unloading an unknown model must fail: %s %q", st, msg)
	}
}

func TestProbeSSHReadsBanner(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			_, _ = c.Write([]byte("SSH-2.0-OpenSSH_9.9\r\n"))
			c.Close()
		}
	}()
	p := testProber(t, false, nil)
	p.sshAddr = ln.Addr().String()
	s := p.probeSSH(context.Background())
	if s.Status != StatusRunning || s.Version != "OpenSSH_9.9" || len(s.Controls) != 0 {
		t.Fatalf("unexpected: %+v", s)
	}
}

func TestSnapshotCachesUntilForced(t *testing.T) {
	f := &fakeOllama{models: []string{}}
	p := testProber(t, false, f.handler())
	first := p.Snapshot(context.Background(), false)
	if len(first) != 4 {
		t.Fatalf("want 4 services, got %d", len(first))
	}
	f.mu.Lock()
	f.models = []string{"llama3.2:3b"}
	f.mu.Unlock()
	if len(p.Snapshot(context.Background(), false)[0].Models) != 0 {
		t.Fatal("expected cached result")
	}
	if len(p.Snapshot(context.Background(), true)[0].Models) != 1 {
		t.Fatal("forced snapshot must re-probe")
	}
}

func TestParseBrewServiceRunning(t *testing.T) {
	cases := []struct {
		in             string
		running, known bool
	}{
		{`[{"name":"ollama","service_name":"homebrew.mxcl.ollama","running":true,"loaded":true}]`, true, true},
		{`[{"name":"ollama","running":false,"loaded":false}]`, false, true},
		{`[]`, false, false},
		{`Error: not json`, false, false},
	}
	for _, c := range cases {
		r, k := ParseBrewServiceRunning(c.in)
		if r != c.running || k != c.known {
			t.Errorf("%q: got %v/%v want %v/%v", c.in, r, k, c.running, c.known)
		}
	}
}

func TestArgumentsKeepOtherInstancesSafe(t *testing.T) {
	app := App{Path: "/usr/bin/python3", Args: []string{"/srv/server.py"}}
	mine := Process{path: "/usr/bin/python3", args: []string{"/usr/bin/python3", "/srv/server.py"}}
	other := Process{path: "/usr/bin/python3", args: []string{"/usr/bin/python3", "/home/me/notebook.py"}}
	if !mine.matches(app) || other.matches(app) {
		t.Fatal("arguments must decide which process belongs to the entry")
	}
	bundle := App{Path: "/Applications/T3 Code.app"}
	if !(Process{path: "/Applications/T3 Code.app/Contents/MacOS/T3 Code"}).matches(bundle) {
		t.Fatal("bundle process not matched")
	}
}

func TestProcessTargetsAreStrict(t *testing.T) {
	if err := ValidateParams(ActionStop, Params{Service: "process", Target: "123:node"}); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []Params{{Service: "process", Target: "node"}, {Service: "process", Target: "1;rm:x"}, {Service: "app", Target: "../x"}} {
		if ValidateParams(ActionStop, bad) == nil {
			t.Errorf("accepted %+v", bad)
		}
	}
	if ValidateParams(ActionStart, Params{Service: "process", Target: "123:node"}) == nil {
		t.Error("a process cannot be started by id")
	}
}

package ci

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestParseInfo(t *testing.T) {
	cases := []struct {
		name, runtime, out string
		cpus               int
		rootless, ok       bool
	}{
		{"podman rootless", "podman", `{"host":{"cpus":8,"memTotal":8589934592,"cgroupControllers":["cpu","memory","pids"],"security":{"rootless":true}}}`, 8, true, true},
		{"podman without cpu delegation", "podman", `{"host":{"cpus":8,"memTotal":8589934592,"cgroupControllers":["memory"],"security":{"rootless":true}}}`, 8, true, false},
		{"docker", "docker", `{"NCPU":4,"MemTotal":8589934592,"OSType":"linux","MemoryLimit":true,"CpuCfsQuota":true,"SecurityOptions":["name=seccomp"]}`, 4, false, true},
		{"docker windows containers", "docker", `{"NCPU":4,"MemTotal":8589934592,"OSType":"windows","MemoryLimit":true,"CpuCfsQuota":true}`, 4, false, false},
		{"docker daemon down", "docker", `{"ServerErrors":["cannot connect"]}`, 0, false, false},
	}
	for _, c := range cases {
		e, err := parseInfo(c.runtime, []byte(c.out))
		if (err == nil) != c.ok || e.cpus != c.cpus || e.rootless != c.rootless {
			t.Errorf("%s: %+v %v", c.name, e, err)
		}
	}
}

func TestRunArgsIsolate(t *testing.T) {
	req := Request{Name: "orbit-0123456789ab", JITConfig: "c2VjcmV0", CPUs: 2, MemoryMB: 3072, Primary: true}
	args := runArgs(Options{Image: DefaultImage}, engine{name: "docker"}, req)
	joined := strings.Join(args[:len(args)-1], " ")
	for _, want := range []string{"--rm", "--cpus 2", "--memory 3072m", "--memory-swap 3072m", "--cpu-shares 128",
		"--cap-drop ALL", "no-new-privileges", "--pids-limit"} {
		if !strings.Contains(joined, want) {
			t.Errorf("missing %q in %s", want, joined)
		}
	}
	for _, never := range []string{"--privileged", "--volume", " -v ", "--mount", "docker.sock", "--network host", req.JITConfig} {
		if strings.Contains(joined, never) {
			t.Errorf("must not contain %q: %s", never, joined)
		}
	}
	if slices.Contains(runArgs(Options{AllowSudo: true}, engine{}, req), "--cap-drop") {
		t.Error("sudo was asked for")
	}
}

type outbox struct {
	mu       sync.Mutex
	statuses []Status
	lines    []string
}

func (o *outbox) send(_ string, payload any) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	switch p := payload.(type) {
	case Status:
		o.statuses = append(o.statuses, p)
	case LogBatch:
		o.lines = append(o.lines, p.Lines...)
	}
	return nil
}

func (o *outbox) wait(t *testing.T, name, state string) Status {
	t.Helper()
	for range 1000 {
		o.mu.Lock()
		for _, s := range o.statuses {
			if s.Name == name && s.State == state {
				o.mu.Unlock()
				return s
			}
		}
		o.mu.Unlock()
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("no %s for %s: %+v", state, name, o.statuses)
	return Status{}
}

// fakeRuntime stands in for docker. It only records and imitates the calls; it
// does not prove isolation, which needs a real runtime.
func fakeRuntime(t *testing.T) engine {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("Windows cannot run the shell script that stands in for docker")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "docker")
	script := `#!/bin/sh
case "$1" in
  run)
    echo "config=$ORBIT_JITCONFIG"
    case "$ORBIT_JITCONFIG" in
      wait) sleep 45; : ;;
      boom) echo "it broke"; exit 3 ;;
    esac ;;
esac
`
	if err := os.WriteFile(path, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	return engine{path: path, name: "docker", cpus: 8, memoryMB: 16384}
}

func TestRunnerLifecycle(t *testing.T) {
	e := fakeRuntime(t)
	m := New(Options{Enabled: true, Image: "local/image:1"}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	m.detect = func(context.Context) (engine, error) { return e, nil }
	out := &outbox{}
	m.SetSender(out.send)
	ctx := context.Background()
	req := func(name, config string) Request {
		return Request{Name: name, JITConfig: config, CPUs: 2, MemoryMB: 3072, MaxMinutes: 5}
	}

	if c := m.Capability(ctx, "arm64"); c == nil || c.CPUs != 4 || c.MemoryMB != 8192 || c.Arch != "arm64" || c.MaxJobs != 1 {
		t.Fatalf("capability: %+v", c)
	}
	m.Start(ctx, req("orbit-000000000001", "ok"))
	out.wait(t, "orbit-000000000001", "exited")
	if !slices.Contains(out.lines, "config=ok") {
		t.Fatalf("lines: %v", out.lines)
	}

	m.Start(ctx, req("orbit-000000000002", "boom"))
	if s := out.wait(t, "orbit-000000000002", "failed"); !strings.Contains(s.Message, "it broke") {
		t.Fatalf("message: %s", s.Message)
	}

	m.Start(ctx, req("orbit-000000000003", "wait"))
	out.wait(t, "orbit-000000000003", "running")
	m.Start(ctx, req("orbit-000000000004", "ok"))
	out.wait(t, "orbit-000000000004", "failed") // the only slot is taken
	big := req("orbit-000000000005", "ok")
	big.CPUs = 32
	m.Start(ctx, big)
	out.wait(t, "orbit-000000000005", "failed")
	m.Cancel("orbit-000000000003")
	out.wait(t, "orbit-000000000003", "failed")
	m.Close()
	if len(m.Running()) != 0 {
		t.Fatal("still running")
	}
}

func TestDisabledDeviceRefuses(t *testing.T) {
	m := New(Options{}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	out := &outbox{}
	m.Start(context.Background(), Request{Name: "orbit-000000000001", JITConfig: "a", CPUs: 1, MemoryMB: 1024, MaxMinutes: 1})
	m.SetSender(out.send) // the refusal waited for a connection
	out.wait(t, "orbit-000000000001", "failed")
	if m.Capability(context.Background(), "amd64") != nil {
		t.Fatal("a disabled device offers nothing")
	}
}

// The entrypoint is run against a stand-in runner that writes and deletes a page
// file the way the real one does.
func TestEntrypointFollowsStepOutput(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the entrypoint only ever runs inside a Linux container")
	}
	home := t.TempDir()
	run := `#!/bin/sh
echo "args $1 $2 env=[${ORBIT_JITCONFIG:-}]"
mkdir -p _diag/pages
echo "step output 1" > _diag/pages/a_1.log
sleep 0.5
echo "step output 2" >> _diag/pages/a_1.log
sleep 0.5
rm _diag/pages/a_1.log
exit 4
`
	if err := os.WriteFile(filepath.Join(home, "run.sh"), []byte(run), 0o700); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("bash", "-c", entrypoint)
	cmd.Env = append(os.Environ(), "RUNNER_HOME="+home, "ORBIT_JITCONFIG=abc")
	out, err := cmd.CombinedOutput()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 4 {
		t.Fatalf("exit: %v\n%s", err, out)
	}
	for _, want := range []string{"args --jitconfig abc env=[]", "step output 1", "step output 2"} {
		if !strings.Contains(string(out), want) {
			t.Fatalf("missing %q in %s", want, out)
		}
	}
}

func TestNoNewPrivileges(t *testing.T) {
	path := filepath.Join(t.TempDir(), "status")
	for content, want := range map[string]bool{"Name:\tx\nNoNewPrivs:\t1\n": true, "NoNewPrivs:\t0\n": false} {
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		if noNewPrivileges(path) != want {
			t.Errorf("%q: want %v", content, want)
		}
	}
}

func TestAbsurdSizesDoNotWrapAround(t *testing.T) {
	m := New(Options{Enabled: true, CPUs: 4, MemoryMB: 4096, MaxJobs: 2}, slog.New(slog.DiscardHandler))
	e := engine{cpus: 8, memoryMB: 8192}
	if err := m.admit(e, Request{Name: "a", CPUs: 1, MemoryMB: 1024}, nil); err != nil {
		t.Fatal(err)
	}
	if err := m.admit(e, Request{Name: "b", CPUs: math.MaxInt, MemoryMB: math.MaxInt}, nil); err == nil {
		t.Fatal("more than the whole device")
	}
}

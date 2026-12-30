package workloads

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

func sample() Workload {
	return Workload{ID: "wl_0123456789ab", Name: "Game night", Revision: 1, Wanted: Running, Containers: []Container{{
		Name: "server", Image: "docker.io/itzg/minecraft-server@sha256:" + strings.Repeat("4", 64),
		Env: map[string]string{"TYPE": "VANILLA", "EULA": "TRUE"}, User: 1000,
		MemoryMB: 3584, CPUs: 1.5, PIDs: 512, StopSeconds: 60,
		Health:  Health{Command: []string{"mc-health"}, IntervalSeconds: 10, StartSeconds: 600},
		Volumes: []Volume{{Name: "data", Path: "/data"}}, Ports: []Port{{Container: 25565, Host: PortMin}},
	}}}
}

func TestQuadletFiles(t *testing.T) {
	w := sample()
	w.Containers[0].Env["MOTD"] = "Hello there; all"
	files, err := Files(w)
	if err != nil {
		t.Fatal(err)
	}
	for name, got := range files {
		path := filepath.Join("testdata", name)
		if os.Getenv("UPDATE_GOLDEN") != "" {
			if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		want, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if got != strings.ReplaceAll(string(want), "\r", "") {
			t.Errorf("%s differs:\n%s", name, got)
		}
	}
	if len(files) != 3 {
		t.Fatalf("%d files", len(files))
	}
	off := sample()
	off.Wanted = Stopped
	files, _ = Files(off)
	if strings.Contains(files["orbit-wl_0123456789ab-app-server.container"], "[Install]") {
		t.Fatal("a stopped workload would start with the device")
	}
	bad := sample()
	bad.Containers[0].Env["X"] = "a\nPodmanArgs=--privileged"
	if _, err := Files(bad); err == nil {
		t.Fatal("wrote files for an invalid workload")
	}
}

// machine plays podman, systemd and tailscale.
type machine struct {
	mu     sync.Mutex
	calls  []string
	answer func(line string) (string, error)
}

func (m *machine) run(_ context.Context, _ time.Duration, program string, args ...string) (string, error) {
	line := filepath.Base(program) + " " + strings.Join(args, " ")
	m.mu.Lock()
	defer m.mu.Unlock()
	m.calls = append(m.calls, line)
	return m.answer(line)
}

func (m *machine) called(part string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.ContainsFunc(m.calls, func(c string) bool { return strings.Contains(c, part) })
}

func (m *machine) forget() {
	m.mu.Lock()
	m.calls = nil
	m.mu.Unlock()
}

func TestPodmanLifecycle(t *testing.T) {
	ctx, w := context.Background(), sample()
	image, volume := false, true
	m := &machine{}
	m.answer = func(line string) (string, error) {
		switch {
		case strings.Contains(line, "image exists") && !image, strings.Contains(line, "volume exists") && !volume:
			return "", errors.New("no")
		case strings.Contains(line, "podman pull"):
			image = true
		case strings.Contains(line, "LoadState"):
			return "loaded", nil
		case strings.Contains(line, "podman ps"):
			return "[]", nil
		case strings.Contains(line, "volume ls"):
			return "orbit-wl_0123456789ab-data-data\norbit-wl_0123456789ab-data-old\norbit-wl_0123456789abcd-data-data\nmine", nil
		case strings.Contains(line, "--user stop"):
			return "", errors.New("AppArmor made this look like a failure")
		}
		return "", nil
	}
	p := &podman{dir: filepath.Join(t.TempDir(), "systemd"), run: m.run}
	var steps []string
	note := func(s string) { steps = append(steps, s) }
	if err := p.Start(ctx, w, note); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(steps, []string{"downloading", "starting"}) || !m.called("restart --no-block orbit-wl_0123456789ab-app-server.service") || !m.called("daemon-reload") {
		t.Fatal(steps, m.calls)
	}
	// The same again changes nothing.
	m.forget()
	if err := p.Start(ctx, w, note); err != nil {
		t.Fatal(err)
	}
	if m.called("restart") || m.called("daemon-reload") || m.called("pull") {
		t.Fatal("applying twice did something:", m.calls)
	}
	w.Wanted = Stopped
	if err := p.Stop(ctx, w); err != nil {
		t.Fatal("the containers are gone, so it is stopped:", err)
	}

	// Files of another workload stay, data stays unless asked for.
	other := filepath.Join(p.dir, "orbit-wl_0123456789abcd.network")
	if err := os.WriteFile(other, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	w.Wanted = Removed
	m.forget()
	if err := p.Remove(ctx, w); err != nil {
		t.Fatal(err)
	}
	left, _ := filepath.Glob(filepath.Join(p.dir, "*"))
	if !slices.Equal(left, []string{other}) || m.called("volume rm") || !m.called("network rm") {
		t.Fatal(left, m.calls)
	}
	w.DeleteData = true
	if err := p.Remove(ctx, w); err != nil || !m.called("podman volume rm orbit-wl_0123456789ab-data-data") ||
		!m.called("volume rm orbit-wl_0123456789ab-data-old") || m.called("rm mine") || m.called("rm orbit-wl_0123456789abcd") {
		t.Fatal(err, m.calls)
	}
}

func TestStopWaitsForTheContainer(t *testing.T) {
	m := &machine{answer: func(line string) (string, error) {
		if strings.Contains(line, "podman ps") {
			return `[{"Names":["orbit-wl_0123456789ab-app-server"],"State":"running"}]`, nil
		}
		return "", nil
	}}
	w := sample()
	w.Wanted, w.DeleteData = Removed, true
	p := &podman{dir: t.TempDir(), run: m.run}
	if err := p.Remove(context.Background(), w); err == nil || m.called("volume rm") {
		t.Fatal("deleted data under a running container")
	}
}

func TestJudge(t *testing.T) {
	const unit = "Id=orbit-wl_0123456789ab-app-server.service\n"
	box := func(state, status string) []podmanContainer {
		return []podmanContainer{{Names: []string{"orbit-wl_0123456789ab-app-server"}, State: state, Status: status, StartedAt: 1700000000}}
	}
	for _, c := range []struct {
		name, unit string
		list       []podmanContainer
		wanted     string
		want       string
	}{
		{"healthy", "ActiveState=active\nSubState=running\nMemoryCurrent=1048576", box("running", "Up 3 minutes (healthy)"), Running, "running"},
		{"unhealthy", "ActiveState=active", box("running", "Up 3 minutes (unhealthy)"), Running, "unhealthy"},
		{"waiting for health", "ActiveState=activating\nSubState=start", box("running", "Up 3 seconds (starting)"), Running, "starting"},
		{"crash loop", "ActiveState=activating\nSubState=auto-restart\nNRestarts=2", nil, Running, "starting"},
		{"gave up", "ActiveState=failed\nResult=start-limit-hit", nil, Running, "failed"},
		{"stopped but called failed", "ActiveState=failed\nResult=exit-code", nil, Stopped, "stopped"},
		{"never started", "ActiveState=inactive\nMemoryCurrent=[not set]", nil, Running, "stopped"},
		{"no container behind the unit", "ActiveState=active", nil, Running, "starting"},
		{"unknown unit", "", nil, Running, "stopped"},
		{"ended well, starts again", "ActiveState=inactive\nResult=success\nExecMainExitTimestampMonotonic=5", nil, Running, "stopped"},
	} {
		w := sample()
		w.Wanted = c.wanted
		if got := judge(w, c.list, parseUnits(unit+c.unit)); got.State != c.want {
			t.Errorf("%s: %+v, want %s", c.name, got, c.want)
		}
	}
	two := sample()
	second := two.Containers[0]
	second.Name = "db"
	two.Containers = append(two.Containers, second)
	units := parseUnits(unit + "ActiveState=active\n\nId=orbit-wl_0123456789ab-app-db.service\nActiveState=failed\nResult=oom-kill")
	if got := judge(two, box("running", "Up (healthy)"), units); got.State != "failed" || !strings.Contains(got.Message, "memory") {
		t.Errorf("one failed container of two: %+v", got)
	}
}

// fakeEngine remembers what runs.
type fakeEngine struct {
	mu      sync.Mutex
	memory  int
	own     bool
	state   map[string]string
	starts  int
	removed []bool // with data?
	fail    error
	hold    chan struct{} // Start waits for it or for its end
	// data has the content of volumes by their full name.
	data    map[string]string
	reading chan struct{}   // Export waits for it or for its end
	broken  string          // Import fails for this content
	seen    []Workload      // everything that was started
	boots   map[string]bool // what systemd would start by itself
	bad     string          // images with this in their name spoil the data and fail
	refused string          // images with this in their name cannot be downloaded
	forgot  []string
	stopped int
}

func (f *fakeEngine) Prepare(ctx context.Context, w Workload, _ func(string)) error {
	f.mu.Lock()
	hold, refused := f.hold, f.refused
	f.mu.Unlock()
	if hold != nil {
		select {
		case <-hold:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	if refused != "" && strings.Contains(w.Containers[0].Image, refused) {
		return errors.New("no such image")
	}
	return nil
}
func (f *fakeEngine) Forget(_ context.Context, images []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.forgot = append(f.forgot, images...)
}

func (f *fakeEngine) Info(context.Context) (Info, error) {
	if f.memory == 0 {
		return Info{}, errors.New("no limits")
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return Info{Runtime: "fake", MemoryMB: f.memory, CPUs: 4, OwnImages: f.own}, nil
}
func (f *fakeEngine) set(id, state string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.state[id] = state
}
func (f *fakeEngine) Start(ctx context.Context, w Workload, progress func(string)) error {
	f.mu.Lock()
	f.starts++
	f.seen = append(f.seen, w)
	hold, fail := f.hold, f.fail
	f.mu.Unlock()
	if hold != nil {
		progress("downloading")
		select {
		case <-hold:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	if fail == nil {
		f.set(w.ID, "running")
		f.boot(w)
		f.mu.Lock()
		if f.bad != "" && strings.Contains(w.Containers[0].Image, f.bad) {
			f.state[w.ID] = "failed"
			for _, v := range w.volumes() {
				f.data[volumeName(w.ID, v)] = "converted"
			}
		}
		f.mu.Unlock()
	}
	return fail
}
func (f *fakeEngine) Stop(_ context.Context, w Workload) error {
	f.mu.Lock()
	f.stopped++
	f.mu.Unlock()
	f.set(w.ID, "stopped")
	f.boot(w)
	return nil
}
func (f *fakeEngine) boot(w Workload) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.boots == nil {
		f.boots = map[string]bool{}
	}
	f.boots[w.ID] = w.Wanted == Running && w.TrialOf == ""
}
func (f *fakeEngine) Remove(_ context.Context, w Workload) error {
	f.set(w.ID, "stopped")
	f.mu.Lock()
	defer f.mu.Unlock()
	f.removed = append(f.removed, w.DeleteData)
	for _, v := range w.volumes() {
		if w.DeleteData {
			delete(f.data, volumeName(w.ID, v))
		}
	}
	return nil
}
func (f *fakeEngine) State(_ context.Context, w Workload) (State, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if s := f.state[w.ID]; s == "ended" {
		return State{State: "stopped", Ended: true}, nil
	} else if s != "" {
		return State{State: s}, nil
	}
	return State{State: "stopped"}, nil
}
func (f *fakeEngine) Logs(_ context.Context, w Workload, _, _ string) (Log, error) {
	return Log{Lines: []string{"cannot open port 80", baseName(w.ID) + ".service: Failed"}}, nil
}
func (f *fakeEngine) Secrets(_ context.Context, id string, values map[string]string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	for name, v := range values {
		f.data[secretName(id, name)] = v
	}
	return nil
}
func (f *fakeEngine) Reveal(_ context.Context, w Workload) (map[string]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := map[string]string{}
	for _, name := range w.SecretNames() {
		out[name] = f.data[secretName(w.ID, name)]
	}
	return out, nil
}
func (f *fakeEngine) Erase(_ context.Context, id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	for name := range f.data {
		if strings.HasPrefix(name, baseName(id)+"-") {
			delete(f.data, name)
		}
	}
	return nil
}
func (f *fakeEngine) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.starts
}

type managerBench struct {
	*testing.T
	*Manager
	engine *fakeEngine
	mu     sync.Mutex
	last   Report
	clock  time.Time
	disk   int64
}

func newManagerBench(t *testing.T, e *fakeEngine, path string) *managerBench {
	b := &managerBench{T: t, engine: e, clock: time.Now(), disk: 100 << 30}
	b.Manager = newManager(e, path, filepath.Join(t.TempDir(), "backups"), "test", slog.New(slog.NewTextHandler(io.Discard, nil)))
	b.now = func() time.Time { b.mu.Lock(); defer b.mu.Unlock(); return b.clock }
	b.free = func(string) (int64, error) { b.mu.Lock(); defer b.mu.Unlock(); return b.disk, nil }
	b.SetSender(func(r Report) error { b.mu.Lock(); defer b.mu.Unlock(); b.last = r; return nil })
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { b.Manager.Run(ctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
	return b
}

func (b *managerBench) space(n int64) { b.mu.Lock(); b.disk = n; b.mu.Unlock() }

func (b *managerBench) later(d time.Duration) {
	b.mu.Lock()
	b.clock = b.clock.Add(d)
	b.mu.Unlock()
	b.poke()
}

func (b *managerBench) wait(state string) Entry {
	b.Helper()
	var e Entry
	for range 300 {
		b.mu.Lock()
		if len(b.last.Workloads) > 0 {
			e = b.last.Workloads[len(b.last.Workloads)-1]
		}
		b.mu.Unlock()
		if e.State == state {
			return e
		}
		time.Sleep(10 * time.Millisecond)
	}
	b.Fatalf("state is %+v, want %s", e, state)
	return e
}

func TestManagerFollowsTheWish(t *testing.T) {
	path := filepath.Join(t.TempDir(), "w.json")
	e := &fakeEngine{memory: 8192, state: map[string]string{}}
	b := newManagerBench(t, e, path)
	w := sample()
	if err := b.Set([]Workload{w}); err != nil {
		t.Fatal(err)
	}
	b.wait("running")
	_ = b.Set([]Workload{w})
	b.poke()
	time.Sleep(50 * time.Millisecond)
	if e.count() != 1 {
		t.Fatal("the same list started it again")
	}

	// What systemd gave up on waits for a person, who asks with a new revision.
	e.set(w.ID, "failed")
	b.poke()
	b.wait("failed")
	b.later(time.Hour)
	time.Sleep(50 * time.Millisecond)
	if e.count() != 1 {
		t.Fatal("restarted what had given up")
	}
	w.Revision++
	_ = b.Set([]Workload{w})
	b.wait("running")

	// What silently is not there, such as after a failed network unit, comes back.
	e.set(w.ID, "stopped")
	b.later(time.Hour)
	b.wait("running")

	w.Revision, w.Wanted = w.Revision+1, Stopped
	_ = b.Set([]Workload{w})
	if got := b.wait("stopped"); got.Revision != w.Revision {
		t.Fatal(got)
	}
	// Missing from the list is not removed.
	_ = b.Set(nil)
	time.Sleep(50 * time.Millisecond)
	if len(e.removed) != 0 {
		t.Fatal("removed something that nobody asked to remove")
	}
	w.Revision, w.Wanted = w.Revision+1, Removed
	_ = b.Set([]Workload{w})
	b.wait("removed")
	if !slices.Equal(e.removed, []bool{false}) {
		t.Fatal(e.removed)
	}
}

func TestManagerRunsFromItsCopy(t *testing.T) {
	path := filepath.Join(t.TempDir(), "w.json")
	first := newManagerBench(t, &fakeEngine{memory: 8192, state: map[string]string{}}, path)
	if err := first.Set([]Workload{sample()}); err != nil {
		t.Fatal(err)
	}
	first.wait("running")
	if st, err := os.Stat(path); err != nil || st.Size() == 0 {
		t.Fatal(err)
	}
	second := newManagerBench(t, &fakeEngine{memory: 8192, state: map[string]string{}}, path) // no Set
	second.wait("running")
}

func TestManagerStopsADownload(t *testing.T) {
	e := &fakeEngine{memory: 8192, state: map[string]string{}, hold: make(chan struct{})}
	b := newManagerBench(t, e, filepath.Join(t.TempDir(), "w.json"))
	w := sample()
	_ = b.Set([]Workload{w})
	b.wait("downloading")
	w.Revision, w.Wanted = 2, Stopped
	_ = b.Set([]Workload{w})
	b.wait("stopped")
}

func TestManagerReportsWhatFails(t *testing.T) {
	e := &fakeEngine{memory: 8192, state: map[string]string{}, fail: errors.New("the image could not be downloaded")}
	b := newManagerBench(t, e, filepath.Join(t.TempDir(), "w.json"))
	w := sample()
	_ = b.Set([]Workload{w})
	if got := b.wait("failed"); got.Message != "the image could not be downloaded" {
		t.Fatal(got)
	}
	tries := e.count()
	b.poke()
	time.Sleep(50 * time.Millisecond)
	if e.count() != tries {
		t.Fatal("tried again without a pause")
	}
	e.mu.Lock()
	e.fail = nil
	e.mu.Unlock()
	b.later(time.Hour)
	b.wait("running")

	// A second one would not fit, whatever the control plane says.
	big := sample()
	big.ID, big.Containers[0].MemoryMB = "wl_ffffffffffff", 8192
	_ = b.Set([]Workload{w, big})
	if got := b.wait("failed"); !strings.Contains(got.Message, "memory") {
		t.Fatal(got)
	}
	// An invalid one is refused completely.
	bad := sample()
	bad.Containers[0].MemoryMB = 0
	_ = b.Set([]Workload{bad})
	b.Manager.mu.Lock()
	defer b.Manager.mu.Unlock()
	if len(b.list) != 0 {
		t.Fatal("kept an invalid workload")
	}
}

func TestNothingRunsWithoutLimits(t *testing.T) {
	e := &fakeEngine{state: map[string]string{}}
	b := newManagerBench(t, e, filepath.Join(t.TempDir(), "w.json"))
	_ = b.Set([]Workload{sample()})
	b.wait("failed")
	if e.count() != 0 {
		t.Fatal("started without the account's limits")
	}
}

func TestTailnetPorts(t *testing.T) {
	const served = `{"TCP":{"443":{"HTTPS":true},"25565":{"TCPForward":"127.0.0.1:21000"},"25566":{"TCPForward":"127.0.0.1:21005"},"5432":{"TCPForward":"127.0.0.1:5432"},"9001":{"HTTPS":true},"9002":{"HTTPS":true},"9003":{"HTTPS":true},"9004":{"TCPForward":"127.0.0.1:21010"}},
		"Web":{"server.example.ts.net:443":{"Handlers":{"/":{"Proxy":"http://127.0.0.1:8443"}}},"server.example.ts.net:9001":{"Handlers":{"/":{"Proxy":"http://127.0.0.1:21008"}}},
		"server.example.ts.net:9002":{"Handlers":{"/":{"Proxy":"http://127.0.0.1:21009"}}},"server.example.ts.net:9003":{"Handlers":{"/":{"Proxy":"http://127.0.0.1:21009"},"/x":{"Path":"/srv"}}}}}`
	m := &machine{answer: func(line string) (string, error) {
		switch line {
		case "tailscale status --json":
			return `{"BackendState":"Running","Self":{"DNSName":"server.example.ts.net."}}`, nil
		case "tailscale serve status --json":
			return served, nil
		}
		return "", nil
	}}
	out, err := Tailnet{Run: m.run}.Sync(context.Background(), []Access{{Name: "a", Port: 25565, Host: 21000, Web: false}, {Name: "b", Port: 25570, Host: 21001, Web: false}, {Name: "c", Port: 443, Host: 21002, Web: false}, {Name: "d", Port: 5432, Host: 21003, Web: false},
		{Name: "e", Port: 8443, Host: 8080, Web: false}, {Name: "f", Port: 22, Host: 21004, Web: false}, {Name: "g", Port: 9001, Host: 21008, Web: true}, {Name: "h", Port: 9003, Host: 21009, Web: true}, {Name: "i", Port: 9004, Host: 21010, Web: true}})
	res := out.Ports
	if err != nil || out.Host != "server.example.ts.net" {
		t.Fatal(out, err)
	}
	for i, ok := range []bool{true, true, false, false, false, false, true, false, true} {
		if (res[i].Error == "") != ok {
			t.Errorf("%+v", res[i])
		}
	}
	var changes []string
	for _, c := range m.calls {
		if strings.Contains(c, "--tcp=") || strings.Contains(c, "--https=") {
			changes = append(changes, c)
		}
	}
	if !slices.Equal(changes, []string{"tailscale serve --https=9002 off", "tailscale serve --tcp=9004 off", "tailscale serve --tcp=25566 off",
		"tailscale serve --bg --tcp=25570 tcp://127.0.0.1:21001", "tailscale serve --bg --https=9004 http://127.0.0.1:21010"}) {
		t.Fatal(changes)
	}
}

func TestAccountLimits(t *testing.T) {
	addrs := []netip.Addr{netip.MustParseAddr("127.0.0.1"), netip.MustParseAddr("100.64.0.9"), netip.MustParseAddr("1.1.1.1"), netip.MustParseAddr("100.64.0.9"), netip.MustParseAddr("fe80::1%eth0")}
	if got := exceptions(append(addrs, nameServers("# x\nnameserver 192.168.1.1\nnameserver 127.0.0.53\n")...)); !slices.Equal(got, []string{"100.64.0.9", "fe80::1", "192.168.1.1"}) {
		t.Fatal(got)
	}
	unit := sliceLimits(5000, []string{"100.64.0.9"})
	for _, line := range []string{"MemoryMax=5000M\n", "IPAddressAllow=localhost 10.89.0.0/16 169.254.1.1 100.64.0.9\n", "IPAddressDeny=10.0.0.0/8 172.16.0.0/12 192.168.0.0/16 169.254.0.0/16 100.64.0.0/10 fc00::/7 fe80::/10\n"} {
		if !strings.Contains(unit, line) {
			t.Errorf("%q is missing in\n%s", line, unit)
		}
	}
	for _, c := range []struct{ wanted, total, want int }{{0, 7200, 5152}, {4000, 7200, 4000}, {7000, 7200, 0}, {0, 2500, 0}, {-5, 7200, 0}} {
		if got, err := accountMemory(c.wanted, c.total); got != c.want || (err == nil) != (c.want > 0) {
			t.Errorf("%+v: %d %v", c, got, err)
		}
	}
}

func TestCleanLines(t *testing.T) {
	noise := "2026-12-25 17:57:00.15822411 +0000 UTC m=+0.147519490 container died 6cdb (image=x)\n" + strings.Repeat("a1", 32) + "\nError: 2026-12-25 no such secret"
	if got := cleanLines(noise); !slices.Equal(got, []string{"Error: 2026-12-25 no such secret"}) {
		t.Fatalf("%q", got)
	}
	if got := cleanLines("\x1b[32mDone\x1b[0m!\r\n\n>\x07 ok"); !slices.Equal(got, []string{"Done!", "> ok"}) {
		t.Fatalf("%q", got)
	}
}

func TestCronList(t *testing.T) {
	for _, before := range []string{"", "ann\n", "ann\nben"} {
		with := withLine(before, AccountName)
		if withLine(with, AccountName) != with || !strings.HasSuffix(with, "\n"+AccountName+"\n") && before != "" {
			t.Errorf("%q becomes %q", before, with)
		}
		if after := withoutLine(with, AccountName); strings.TrimSpace(after) != strings.TrimSpace(before) {
			t.Errorf("%q comes back as %q", before, after)
		}
	}
}

// An image without a shell can check its health, and nothing changes for those that
// are installed: another file would start them again.
func TestHealthCheckWithoutShell(t *testing.T) {
	c := Container{Name: "server", Image: "x", MemoryMB: 64, CPUs: 1, PIDs: 16, StopSeconds: 1, Health: Health{Command: []string{"/program", "check"}, IntervalSeconds: 5, StartSeconds: 5}}
	w := Workload{ID: "wl_0123456789ab", Name: "A", Containers: []Container{c}}
	if got := containerFile(w, c, nil); !strings.Contains(got, "\nHealthCmd=/program check\n") {
		t.Error(got)
	}
	c.Health.Exec = true
	if got := containerFile(w, c, nil); !strings.Contains(got, "\nHealthCmd=[\"/program\",\"check\"]\n") {
		t.Error(got)
	}
}

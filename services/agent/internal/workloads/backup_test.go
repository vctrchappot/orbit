package workloads

import (
	"archive/tar"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

func (f *fakeEngine) Size(context.Context, Workload) (int64, error) { return 1 << 20, nil }

func (f *fakeEngine) Export(ctx context.Context, w Workload, volume string, to io.Writer) (string, error) {
	f.mu.Lock()
	text, state, wait := f.data[volumeName(w.ID, volume)], f.state[w.ID], f.reading
	f.mu.Unlock()
	if state != "stopped" {
		return "", errors.New("it still runs")
	}
	if wait != nil {
		select {
		case <-wait:
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
	out := tar.NewWriter(to)
	_ = out.WriteHeader(&tar.Header{Name: "file", Size: int64(len(text)), Mode: 0o600})
	_, _ = out.Write([]byte(text))
	return "700", out.Close()
}

func (f *fakeEngine) Import(_ context.Context, w Workload, volume, mode string, from io.Reader) error {
	r := tar.NewReader(from)
	if _, err := r.Next(); err != nil {
		return err
	}
	raw, err := io.ReadAll(r)
	f.mu.Lock()
	defer f.mu.Unlock()
	f.data[volumeName(w.ID, volume)] = "half"
	if err != nil || mode != "700" || f.state[w.ID] == "running" || f.boots[w.ID] || string(raw) == f.broken {
		return errors.New("the import failed")
	}
	f.data[volumeName(w.ID, volume)] = string(raw)
	return nil
}

func (f *fakeEngine) content(id, volume string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.data[volumeName(id, volume)]
}

func (f *fakeEngine) write(id, volume, text string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.data[volumeName(id, volume)] = text
}

func newBackupBench(t *testing.T) (*managerBench, *fakeEngine, Workload) {
	t.Helper()
	if runtime.GOOS == "windows" {
		// Workloads run on Linux only. Windows does not delete a file that another
		// goroutine is reading, so these tests would fail there now and then.
		t.Skip("backups are made on Linux only")
	}
	w := notes()
	e := &fakeEngine{memory: 4096, own: true, state: map[string]string{}, data: map[string]string{}}
	b := newManagerBench(t, e, filepath.Join(t.TempDir(), "list.json"))
	b.free = func(string) (int64, error) { return 100 << 30, nil }
	b.trialRuns = 20 * time.Millisecond
	e.write(w.ID, "db", "one")
	if err := b.Set([]Workload{w}); err != nil {
		t.Fatal(err)
	}
	b.wait("running")
	return b, e, w
}

// idle waits until nothing is being done and returns the backups.
func (b *managerBench) idle(id string) []Backup {
	b.Helper()
	for range 500 {
		time.Sleep(5 * time.Millisecond)
		b.Manager.mu.Lock()
		busy := b.copying || b.jobs[id].cancel != nil || b.jobs[id].done == 0
		b.Manager.mu.Unlock()
		_, unfinished := b.journal(id)
		if !busy && !unfinished {
			list, err := b.Backups(id)
			if err != nil {
				b.Fatal(err)
			}
			return list
		}
	}
	b.Fatal("the work does not end")
	return nil
}

func (b *managerBench) do(id, action, backup string) {
	b.Helper()
	if err := b.Do(context.Background(), id, action, backup); err != nil {
		b.Fatal(action, ": ", err)
	}
}

func TestBackupAndRestore(t *testing.T) {
	b, e, w := newBackupBench(t)
	b.do(w.ID, "create", "")
	list := b.idle(w.ID)
	if len(list) != 1 || list[0].Kind != BackupManual || list[0].Volumes[0].Mode != "700" || list[0].Bytes == 0 || !strings.Contains(list[0].Images["db"], "postgres@sha256") {
		t.Fatalf("%+v", list)
	}
	if e := b.wait("running"); e.LastBackup == nil || e.BackupProblem != "" {
		t.Fatalf("%+v", e)
	}
	first := list[0].ID
	e.write(w.ID, "db", "two")
	b.do(w.ID, "restore", first)
	list = b.idle(w.ID)
	if got := e.content(w.ID, "db"); got != "one" {
		t.Fatalf("the data is %q", got)
	}
	e.mu.Lock()
	if !e.boots[w.ID] {
		t.Error("it would not start with the device any more")
	}
	e.mu.Unlock()
	if len(list) != 2 || list[0].Kind != BackupBefore {
		t.Fatalf("%+v", list)
	}
	b.wait("running")
	// What the restore replaced can come back, although such copies are few.
	for range 3 {
		b.do(w.ID, "restore", list[0].ID)
		list = b.idle(w.ID)
	}
	if n := len(list); n != 1+keepBefore {
		t.Fatalf("%d backups are left", n)
	}
	if info, err := os.Stat(b.folder(w.ID, first, "db.tar.gz")); err != nil || info.Mode().Perm()&0o077 != 0 && os.PathSeparator == '/' {
		t.Fatal(info, err)
	}
	b.do(w.ID, "delete", first)
	for _, bad := range []struct{ id, action, backup string }{{w.ID, "restore", first}, {w.ID, "delete", "../../x"}, {"wl_unknown00", "create", ""}, {w.ID, "run", list[0].ID}} {
		if b.Do(context.Background(), bad.id, bad.action, bad.backup) == nil {
			t.Errorf("did %+v", bad)
		}
	}
}

func TestDamagedBackupChangesNothing(t *testing.T) {
	b, e, w := newBackupBench(t)
	b.do(w.ID, "create", "")
	name := b.idle(w.ID)[0].ID
	path := b.folder(w.ID, name, "db.tar.gz")
	raw, _ := os.ReadFile(path)
	raw[len(raw)/2] ^= 0xff
	_ = os.WriteFile(path, raw, 0o600)
	e.write(w.ID, "db", "two")
	b.do(w.ID, "restore", name)
	b.idle(w.ID)
	if got := e.content(w.ID, "db"); got != "two" {
		t.Fatalf("the data is %q", got)
	}
	if e := b.wait("running"); !strings.Contains(e.BackupProblem, "damaged") {
		t.Fatalf("%+v", e)
	}
}

func TestFailedRestoreBringsTheDataBack(t *testing.T) {
	b, e, w := newBackupBench(t)
	b.do(w.ID, "create", "")
	name := b.idle(w.ID)[0].ID
	e.write(w.ID, "db", "two")
	e.mu.Lock()
	e.broken = "one"
	e.mu.Unlock()
	b.do(w.ID, "restore", name)
	b.idle(w.ID)
	if got := e.content(w.ID, "db"); got != "two" {
		t.Fatalf("the data is %q", got)
	}
	if e := b.wait("running"); !strings.Contains(e.BackupProblem, "as it was before") {
		t.Fatalf("%+v", e)
	}
}

func TestInterruptedRestoreIsFinishedBeforeAnythingStarts(t *testing.T) {
	b, e, w := newBackupBench(t)
	b.do(w.ID, "create", "")
	name := b.idle(w.ID)[0].ID
	// As after a power cut: half of the data, the journal, and nothing runs.
	e.write(w.ID, "db", "half")
	e.set(w.ID, "stopped")
	starts := e.count()
	again := newManager(e, b.path, b.backups, "test", b.logger)
	again.free = b.free
	if err := writeJSON(b.folder(w.ID, journalFile), journal{Restore: name}); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(b.folder(w.ID, "20260101-000000"+partial), 0o700); err != nil {
		t.Fatal(err)
	}
	again.tidy()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { again.Run(ctx); close(done) }()
	defer func() { cancel(); <-done }()
	for range 500 {
		if e.count() > starts {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if e.count() == starts || e.content(w.ID, "db") != "one" {
		t.Fatalf("started %d times with %q", e.count()-starts, e.content(w.ID, "db"))
	}
	if left, _ := filepath.Glob(b.folder(w.ID, "*"+partial)); len(left) > 0 {
		t.Error("left behind:", left)
	}
}

func TestStoppingEndsABackup(t *testing.T) {
	b, e, w := newBackupBench(t)
	e.mu.Lock()
	e.reading = make(chan struct{})
	e.mu.Unlock()
	b.do(w.ID, "create", "")
	b.wait("backing_up")
	if err := b.Do(context.Background(), w.ID, "create", ""); !errors.Is(err, errBusy) {
		t.Error("two backups at once:", err)
	}
	w.Wanted, w.Revision = Stopped, 2
	if err := b.Set([]Workload{w}); err != nil {
		t.Fatal(err)
	}
	if e := b.wait("stopped"); e.BackupProblem != "" {
		t.Errorf("%+v", e)
	}
	if list := b.idle(w.ID); len(list) != 0 {
		t.Fatalf("%+v", list)
	}
}

func TestDailyBackup(t *testing.T) {
	b, _, w := newBackupBench(t)
	hour := 4
	w.BackupHour, w.Revision = &hour, 2
	at := func(day, hour int) {
		b.mu.Lock()
		b.clock = time.Date(2027, 3, day, hour, 10, 0, 0, time.Local)
		b.mu.Unlock()
		b.poke()
	}
	at(1, 10)
	if err := b.Set([]Workload{w}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(50 * time.Millisecond)
	if list := b.idle(w.ID); len(list) != 0 {
		t.Fatal("a new application is not stopped in the middle of the day")
	}
	count := func(want int) {
		t.Helper()
		var list []Backup
		for range 400 {
			if list = b.idle(w.ID); len(list) == want {
				time.Sleep(20 * time.Millisecond)
				if list = b.idle(w.ID); len(list) == want {
					return
				}
			}
			time.Sleep(5 * time.Millisecond)
		}
		t.Fatalf("%d backups, want %d", len(list), want)
	}
	for day := 2; day < 12; day++ {
		at(day, 4)
		count(min(day-1, keepDaily))
	}
	at(12, 10) // off at night: not yet
	time.Sleep(50 * time.Millisecond)
	if list := b.idle(w.ID); list[0].CreatedAt.Local().Day() != 11 {
		t.Fatal("too early", list[0])
	}
	at(12, 23) // too long ago now
	for range 400 {
		if b.idle(w.ID)[0].CreatedAt.Local().Day() == 12 {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("a missed backup was not made later")
}

func TestTryingABackup(t *testing.T) {
	b, e, w := newBackupBench(t)
	b.do(w.ID, "create", "")
	name := b.idle(w.ID)[0].ID
	starts := e.count()
	e.write(w.ID, "db", "two")
	b.do(w.ID, "test", name)
	list := b.idle(w.ID)
	if list[0].TestedAt == nil || list[0].TestProblem != "" {
		t.Fatalf("%+v", list[0])
	}
	e.mu.Lock()
	copied := e.seen[starts]
	left := len(e.data)
	e.mu.Unlock()
	if copied.ID == w.ID || copied.TrialOf != w.ID || copied.Containers[1].Ports != nil || w.Containers[1].Ports == nil {
		t.Fatalf("%+v", copied)
	}
	if left != 1 || e.content(w.ID, "db") != "two" {
		t.Fatal("the test touched the data or left something")
	}
	files, err := Files(copied)
	if err != nil {
		t.Fatal(err)
	}
	all := strings.Join(slices.Collect(func(yield func(string) bool) {
		for _, text := range files {
			if !yield(text) {
				return
			}
		}
	}), "")
	for _, part := range []string{"Internal=true", "Sysctl=net.ipv4.ip_unprivileged_port_start=0", "Secret=orbit-" + w.ID + "-secret-dbpass"} {
		if !strings.Contains(all, part) {
			t.Errorf("the copy lacks %q", part)
		}
	}
	for _, part := range []string{"PublishPort", "[Install]"} {
		if strings.Contains(all, part) {
			t.Errorf("the copy has %q", part)
		}
	}

	e.mu.Lock()
	e.fail = errors.New("no")
	e.mu.Unlock()
	b.do(w.ID, "test", name)
	if list = b.idle(w.ID); list[0].TestProblem == "" {
		t.Fatalf("%+v", list[0])
	}
	if e := b.wait("running"); !strings.Contains(e.BackupProblem, "failed its test") {
		t.Fatalf("%+v", e)
	}
	if got := b.lastWords(context.Background(), w); !strings.Contains(got, "Last line of app: cannot open port 80") || strings.Contains(got, ".service") {
		t.Error(got)
	}
	b.engine.memory = 800
	if err := b.Do(context.Background(), w.ID, "test", name); err == nil || !strings.Contains(err.Error(), "memory") {
		t.Error("no room for a second copy:", err)
	}
}

func TestNoBackupWithoutSpace(t *testing.T) {
	b, e, w := newBackupBench(t)
	b.free = func(string) (int64, error) { return spareBytes, nil }
	stops := e.count()
	b.do(w.ID, "create", "")
	b.idle(w.ID)
	if entry := b.wait("running"); !strings.Contains(entry.BackupProblem, "not enough space") || e.count() != stops {
		t.Fatalf("%+v", entry)
	}
}

func TestDeletingTheDataDeletesTheBackups(t *testing.T) {
	b, _, w := newBackupBench(t)
	b.do(w.ID, "create", "")
	b.idle(w.ID)
	w.Wanted, w.Revision, w.DeleteData = Removed, 2, true
	if err := b.Set([]Workload{w}); err != nil {
		t.Fatal(err)
	}
	b.wait(Removed)
	if _, err := os.Stat(b.folder(w.ID)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("the backups are still there")
	}
}

func TestPodmanCopiesVolumes(t *testing.T) {
	m := &machine{answer: func(line string) (string, error) {
		switch {
		case strings.Contains(line, "volume inspect"):
			return "/home/x/volumes/v/_data", nil
		case strings.Contains(line, "stat"):
			return "750", nil
		case strings.Contains(line, "du -sk"):
			return "2048\t/home/x", nil
		}
		return "", nil
	}}
	ctx, w := context.Background(), sample()
	p := &podman{run: m.run, pipe: func(ctx context.Context, limit time.Duration, in io.Reader, out io.Writer, program string, args ...string) error {
		if in != nil {
			_, _ = io.Copy(io.Discard, in)
		} else {
			_, _ = out.Write([]byte("tar"))
		}
		_, err := m.run(ctx, limit, program, args...)
		return err
	}}
	if n, err := p.Size(ctx, w); n != 2<<20 || err != nil {
		t.Error(n, err)
	}
	var out strings.Builder
	if mode, err := p.Export(ctx, w, "data", &out); mode != "750" || err != nil || out.String() != "tar" {
		t.Error(mode, err)
	}
	if p.Import(ctx, w, "data", "u+s", strings.NewReader("tar")) == nil {
		t.Error("took strange permissions")
	}
	m.forget()
	if err := p.Import(ctx, w, "data", "750", strings.NewReader("tar")); err != nil {
		t.Fatal(err)
	}
	want := []string{"volume exists", "volume rm", "volume create", "volume import", "volume inspect", "unshare chmod 750 /home/x"}
	for i, part := range want {
		if i >= len(m.calls) || !strings.Contains(m.calls[i], part) {
			t.Fatalf("call %d is not %q: %q", i, part, m.calls)
		}
	}
}

func TestPodmanRecoversAfterAKill(t *testing.T) {
	broken := true
	m := &machine{answer: func(line string) (string, error) {
		switch {
		case strings.Contains(line, "system migrate"):
			broken = false
		case strings.Contains(line, "podman ps") && broken:
			return "", errors.New(`invalid internal status, try resetting the pause process with "podman system migrate": could not find any running process`)
		case strings.Contains(line, "podman ps"):
			return "[]", nil
		}
		return "", nil
	}}
	if _, err := (&podman{run: m.run}).containers(context.Background(), "wl_0123456789ab"); err != nil {
		t.Fatal(err)
	}
}

// Reading a large backup takes a while; a power cut meanwhile must not make
// systemd start the workload before the restore is finished.
func TestRestoreFirstKeepsTheWorkloadFromStartingWithTheDevice(t *testing.T) {
	b, e, w := newBackupBench(t)
	b.do(w.ID, "create", "")
	name := b.idle(w.ID)[0].ID
	if err := writeJSON(b.folder(w.ID, journalFile), journal{Restore: name}); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(b.folder(w.ID, name, "db.tar.gz"), 3); err != nil {
		t.Fatal(err) // stops the restore while it reads the backup
	}
	if err := b.finishRestore(context.Background(), w, &job{}); err == nil {
		t.Fatal("a damaged backup was restored")
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.boots[w.ID] {
		t.Error("it would start with the device in the middle of a restore")
	}
}

package workloads

import (
	"context"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

const newDigest = "@sha256:8888888888888888888888888888888888888888888888888888888888888888"

// newer asks for another version of the first container.
func newer(w Workload) Workload {
	old := w.Containers[0]
	w.Containers = slices.Clone(w.Containers)
	w.Containers[0].Image, w.Containers[0].Tag = imageRepo(old.Image)+newDigest, "18"
	w.Revision++
	w.Update = &Update{Revision: w.Revision, Previous: map[string]Version{old.Name: {Image: old.Image, Tag: old.Tag}}}
	return w
}

func (b *managerBench) set(w Workload) {
	b.Helper()
	if err := b.Set([]Workload{w}); err != nil {
		b.Fatal(err)
	}
}

// result waits for the end of an update.
func (b *managerBench) result(revision int64) Entry {
	b.Helper()
	for range 600 {
		b.mu.Lock()
		var e Entry
		if len(b.last.Workloads) > 0 {
			e = b.last.Workloads[0]
		}
		b.mu.Unlock()
		if e.Update != nil && e.Update.Revision == revision && e.State == Running && !e.Updating {
			return e
		}
		time.Sleep(5 * time.Millisecond)
	}
	b.Fatal("the update does not end")
	return Entry{}
}

func (f *fakeEngine) lastImage() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.seen[len(f.seen)-1].Containers[0].Image
}

func TestUpdateThatWorks(t *testing.T) {
	b, e, w := newBackupBench(t)
	next := newer(w)
	b.set(next)
	got := b.result(next.Revision)
	list := b.idle(w.ID)
	if !got.Update.OK || e.lastImage() != next.Containers[0].Image || e.content(w.ID, "db") != "one" {
		t.Fatalf("%+v %s", got.Update, e.lastImage())
	}
	if len(list) != 1 || list[0].Kind != BackupUpdate || list[0].Images["db"] != w.Containers[0].Image {
		t.Fatalf("%+v", list)
	}
	e.mu.Lock()
	forgot := slices.Clone(e.forgot)
	e.mu.Unlock()
	if !slices.Equal(forgot, []string{w.Containers[0].Image}) {
		t.Fatal(forgot)
	}
	// Core drops the note about the update. Nothing happens because of that.
	starts := e.count()
	next.Update, next.Revision = nil, next.Revision+1
	b.set(next)
	b.wait(Running)
	b.idle(w.ID)
	if e.lastImage() != next.Containers[0].Image || e.count() > starts+2 {
		t.Fatal(e.lastImage(), e.count()-starts)
	}
}

func TestUpdateThatFailsBringsEverythingBack(t *testing.T) {
	b, e, w := newBackupBench(t)
	e.mu.Lock()
	e.bad = newDigest
	e.mu.Unlock()
	next := newer(w)
	b.set(next)
	got := b.result(next.Revision)
	b.idle(w.ID)
	if got.Update.OK || !strings.Contains(got.Update.Message, "cannot open port 80") {
		t.Fatalf("%+v", got.Update)
	}
	if e.lastImage() != w.Containers[0].Image || e.content(w.ID, "db") != "one" {
		t.Fatalf("runs %s with %q", e.lastImage(), e.content(w.ID, "db"))
	}
	// It is not tried again by itself, also not by a program that starts anew.
	b.later(time.Hour)
	again := newManager(e, b.path, b.backups, "test", b.logger)
	if now, updates := again.settled(next); updates || now.Containers[0].Image != w.Containers[0].Image {
		t.Fatal("it would try again")
	}
	if now, _ := b.wanted(w.ID); now.Containers[0].Image != w.Containers[0].Image {
		t.Fatal("logs and backups are of the wrong version")
	}
}

func TestUpdateThatCannotBeDownloadedStopsNothing(t *testing.T) {
	b, e, w := newBackupBench(t)
	e.mu.Lock()
	e.refused = newDigest
	stopped := e.stopped
	e.mu.Unlock()
	next := newer(w)
	b.set(next)
	got := b.result(next.Revision)
	e.mu.Lock()
	defer e.mu.Unlock()
	if got.Update.OK || !strings.HasPrefix(got.Update.Message, "Nothing was changed") || e.stopped != stopped {
		t.Fatalf("%+v, stopped %d times", got.Update, e.stopped-stopped)
	}
	if _, found := b.journal(w.ID); found {
		t.Fatal("left a journal")
	}
}

func TestUpdateWithoutSpaceForABackupChangesNothing(t *testing.T) {
	b, e, w := newBackupBench(t)
	b.free = func(string) (int64, error) { return 0, nil }
	next := newer(w)
	b.set(next)
	if got := b.result(next.Revision); got.Update.OK || !strings.Contains(got.Update.Message, "space") || e.lastImage() != w.Containers[0].Image {
		t.Fatalf("%+v", got.Update)
	}
}

func TestInterruptedUpdate(t *testing.T) {
	for _, c := range []struct {
		name  string
		undo  string
		bad   bool
		image int // 0 the old one, 1 the new one
		data  string
	}{
		{"finishes", "", false, 1, "half"},
		{"and turns out bad", "", true, 0, "one"},
		{"while going back", "It did not start", false, 0, "one"},
	} {
		t.Run(c.name, func(t *testing.T) {
			b, e, w := newBackupBench(t)
			b.do(w.ID, "create", "")
			before := b.idle(w.ID)[0].ID
			next := newer(w)
			e.write(w.ID, "db", "half")
			e.set(w.ID, "stopped")
			e.mu.Lock()
			if c.bad {
				e.bad = newDigest
			}
			e.mu.Unlock()
			// As after a power cut, a new program finds the journal.
			if err := writeJSON(b.folder(w.ID, journalFile), journal{Update: next.Revision, Before: before, Undo: c.undo}); err != nil {
				t.Fatal(err)
			}
			b.set(next)
			got := b.result(next.Revision)
			b.idle(w.ID)
			want := []string{w.Containers[0].Image, next.Containers[0].Image}[c.image]
			if got.Update.OK != (c.image == 1) || e.lastImage() != want || e.content(w.ID, "db") != c.data {
				t.Fatalf("%+v runs %s with %q", got.Update, e.lastImage(), e.content(w.ID, "db"))
			}
		})
	}
}

func TestStoppingBeforeTheNewVersionIsThere(t *testing.T) {
	b, e, w := newBackupBench(t)
	e.mu.Lock()
	e.hold = make(chan struct{})
	e.mu.Unlock()
	next := newer(w)
	b.set(next)
	for range 200 {
		b.mu.Lock()
		updating := len(b.last.Workloads) > 0 && b.last.Workloads[0].Updating && b.last.Workloads[0].State == Running
		b.mu.Unlock()
		if updating {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	next.Wanted, next.Revision = Stopped, next.Revision+1
	b.set(next)
	b.wait(Stopped)
	if _, ok := b.updated(w.ID); ok {
		t.Fatal("it was tried without running")
	}
	// Started again, the update goes on.
	e.mu.Lock()
	e.hold = nil
	e.mu.Unlock()
	next.Wanted, next.Revision = Running, next.Revision+1
	b.set(next)
	if got := b.result(next.Update.Revision); !got.Update.OK {
		t.Fatalf("%+v", got.Update)
	}
}

func TestUpdateOnlyChangesTheVersion(t *testing.T) {
	for name, change := range map[string]func(*Workload){
		"another image":     func(w *Workload) { w.Update.Previous["db"] = Version{Image: "docker.io/x/y" + newDigest} },
		"another container": func(w *Workload) { w.Update.Previous["x"] = w.Update.Previous["db"] },
		"no digest":         func(w *Workload) { w.Update.Previous["db"] = Version{Image: "docker.io/library/postgres"} },
		"line in the tag":   func(w *Workload) { w.Containers[0].Tag = "18\nPodmanArgs=--privileged" },
		"later revision":    func(w *Workload) { w.Update.Revision++ },
		"nothing before":    func(w *Workload) { w.Update.Previous = nil },
	} {
		w := newer(notes())
		if err := w.Validate(); err != nil {
			t.Fatal(err)
		}
		change(&w)
		if w.Validate() == nil {
			t.Errorf("%s was accepted", name)
		}
	}
}

func TestLogins(t *testing.T) {
	b, _, _ := newBackupBench(t)
	ctx := context.Background()
	b.registry = func() *registry { r, _, _ := fakeRegistry(t); return r }
	if err := b.SaveRegistry(ctx, "https://Example.com/", "ann", "wrong"); err == nil || strings.Contains(err.Error(), "wrong") {
		t.Fatal(err)
	}
	if len(b.logins.list()) != 0 {
		t.Fatal("kept a login that does not work")
	}
	if err := b.SaveRegistry(ctx, "https://Example.com/", "ann", "s3cret:x"); err != nil {
		t.Fatal(err)
	}
	if got := b.logins.list(); len(got) != 1 || got[0] != (Registry{"example.com", "ann"}) {
		t.Fatal(got)
	}
	if user, pass := b.logins.find("example.com"); user != "ann" || pass != "s3cret:x" {
		t.Fatal(user, pass)
	}
	if user, _ := b.logins.find("ghcr.io"); user != "" {
		t.Fatal("another registry would get it")
	}
	if st, err := os.Stat(b.logins.path); err != nil || st.Mode().Perm() != 0o600 {
		t.Fatal(st.Mode(), err)
	}
	// The image itself may be for another processor than that of this machine.
	if _, err := b.Image(ctx, "example.com/a/b"); err != nil && strings.Contains(err.Error(), "login") {
		t.Fatal(err)
	}
	if err := b.logins.save("example.com", "ann", "expired"); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Image(ctx, "example.com/a/b"); err == nil || !strings.Contains(err.Error(), "saved login") {
		t.Fatal("the login was not used:", err)
	}
	for _, bad := range [][3]string{{"localhost", "a", "b"}, {"10.0.0.1", "a", "b"}, {"ghcr.io", "a:b", "c"}, {"ghcr.io", "a", "b\nc"}, {"ghcr.io", "", "c"}, {"ghcr.io", "a", ""}} {
		if b.SaveRegistry(ctx, bad[0], bad[1], bad[2]) == nil {
			t.Error("accepted", bad)
		}
	}
	if err := b.DeleteRegistry("example.com"); err != nil || len(b.logins.list()) != 0 {
		t.Fatal(err)
	}
	if host, ok := RegistryHost("https://index.docker.io/v1/"); host != "docker.io" || !ok {
		t.Fatal(host, ok)
	}
}

func TestUsage(t *testing.T) {
	w := sample()
	unit, box := containerUnit(w.ID, "server"), podmanContainer{Names: []string{containerName(w.ID, "server")}, State: "running", Pid: 7}
	in := int64(1000)
	m := &meter{traffic: func(int) (int64, bool) { return in, true }}
	at := time.Unix(1000, 0)
	units := func(cpu int64) map[string]unitState {
		return map[string]unitState{unit: {memory: 9, tasks: 3, restarts: 1, cpu: cpu}}
	}
	first := m.read(w, []podmanContainer{box}, units(0), at)
	if len(first) != 1 || first[0].CPUPercent != nil || first[0].MemoryBytes != 9 || first[0].PIDs != 3 || first[0].Restarts != 1 {
		t.Fatalf("%+v", first)
	}
	in = 21000
	got := m.read(w, []podmanContainer{box}, units(15e9), at.Add(10*time.Second))[0]
	if *got.CPUPercent != 150 || *got.NetworkRate != 2000 {
		t.Fatalf("%v %v", *got.CPUPercent, *got.NetworkRate)
	}
	box.Pid = 8 // started again: no jump
	if got := m.read(w, []podmanContainer{box}, units(1), at.Add(20*time.Second))[0]; got.CPUPercent != nil || got.NetworkRate != nil {
		t.Fatalf("%+v", got)
	}
	box.State = "exited"
	if got := m.read(w, []podmanContainer{box}, units(1), at.Add(30*time.Second)); len(got) != 0 {
		t.Fatalf("%+v", got)
	}
	total := parseTraffic("Inter-| Receive | Transmit\n face |bytes\n    lo: 68 2 0 0 0 0 0 0 68 2 0 0 0 0 0 0\n  eth0:1130 13 0 0 0 0 0 0 558 7 0 0 0 0 0 0\n")
	if total != 68+1130+558 {
		t.Fatal(total)
	}
}

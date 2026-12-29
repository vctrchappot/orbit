package workloads

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestRestartAndSignal(t *testing.T) {
	w := sample()
	c := &w.Containers[0]
	text := func() string {
		t.Helper()
		files, err := Files(w)
		if err != nil {
			t.Fatal(err)
		}
		return files["orbit-wl_0123456789ab-app-server.container"]
	}
	c.Restart, c.StopSignal = RestartNever, "SIGINT"
	for _, line := range []string{"Restart=no\n", "PodmanArgs=--stop-signal=SIGINT\n", "SuccessExitStatus=143 130\n"} {
		if !strings.Contains(text(), line) {
			t.Errorf("%q is missing in\n%s", line, text())
		}
	}
	if strings.Contains(text(), "RemainAfterExit") {
		t.Error("only a trial needs that")
	}
	w.TrialOf = "wl_0123456789cd"
	if !strings.Contains(text(), "RemainAfterExit=yes\n") {
		t.Error("systemd would forget how a trial ended")
	}
	w.TrialOf = ""
	c.Restart = RestartOnFailure
	if !strings.Contains(text(), "Restart=on-failure\n") {
		t.Error(text())
	}
	if !w.Own() {
		t.Error("another way to run a shipped image needs the owner's permission")
	}
	for _, bad := range [][2]string{{"always", ""}, {"no\nUser=root", ""}, {"", "SIGKILL"}, {"", "SIGTERM --privileged"}, {"", "15"}} {
		if c.Restart, c.StopSignal = bad[0], bad[1]; w.Validate() == nil {
			t.Errorf("%q was accepted", bad)
		}
	}
}

func TestJudgeWhatEnded(t *testing.T) {
	const ended = "ActiveState=inactive\nResult=success\nExecMainExitTimestampMonotonic=5"
	unit := func(name, state string) string { return "Id=orbit-wl_0123456789ab-app-" + name + ".service\n" + state }
	w := sample()
	w.Containers[0].Restart = RestartNever
	for _, c := range []struct {
		name, state, want string
		ended             bool
	}{
		{"done", ended, "stopped", true},
		{"done in a trial", "ActiveState=active\nSubState=exited\nResult=success\nExecMainExitTimestampMonotonic=5", "stopped", true},
		{"never ran", "ActiveState=inactive\nResult=success\nExecMainExitTimestampMonotonic=0", "stopped", false},
		{"failed", "ActiveState=failed\nResult=exit-code\nExecMainExitTimestampMonotonic=5", "failed", false},
	} {
		if got := judge(w, nil, parseUnits(unit("server", c.state))); got.State != c.want || got.Ended != c.ended {
			t.Errorf("%s: %+v", c.name, got)
		}
	}
	// A step that prepares something and is done does not hide the program behind it.
	second := w.Containers[0]
	second.Name, second.Restart = "db", ""
	w.Containers = append(w.Containers, second)
	list := []podmanContainer{{Names: []string{"orbit-wl_0123456789ab-app-db"}, State: "running", Status: "Up"}}
	if got := judge(w, list, parseUnits(unit("server", ended)+"\n\n"+unit("db", "ActiveState=active"))); got.State != Running || got.Ended {
		t.Errorf("%+v", got)
	}
}

func TestWhatEndedStaysOff(t *testing.T) {
	b, e, w := newBackupBench(t)
	w.Containers[0].Restart, w.Revision = RestartNever, 2
	b.set(w)
	b.idle(w.ID)
	starts := e.count()
	e.set(w.ID, "ended")
	b.later(time.Hour)
	b.wait("stopped")
	b.idle(w.ID)
	if e.count() != starts {
		t.Fatal("started again")
	}
	// Not by a program that starts anew either.
	again := newManager(e, b.path, b.backups, "test", b.logger)
	again.check(context.Background())
	if again.jobs[w.ID].cancel != nil || again.jobs[w.ID].done != w.Revision {
		t.Fatal("a restart of the agent starts it again")
	}
	// A person can.
	w.Revision++
	b.set(w)
	b.wait(Running)
	if e.count() != starts+1 {
		t.Fatal(e.count()-starts, "starts")
	}
	// What a restore stopped in the middle of its work is not done.
	b.do(w.ID, "create", "")
	list := b.idle(w.ID)
	starts = e.count()
	b.do(w.ID, "restore", list[0].ID)
	b.idle(w.ID)
	b.wait(Running)
	if e.count() == starts {
		t.Fatal("it stayed off after a restore")
	}
}

func TestLogsGoOn(t *testing.T) {
	const cursor = "s=0a1b;i=2f;b=9c;m=1;t=2;x=3"
	answer := "one\ntwo\n-- cursor: " + cursor
	m := &machine{answer: func(line string) (string, error) { return answer, nil }}
	p, w := &podman{run: m.run}, sample()
	log, err := p.Logs(context.Background(), w, "server", "")
	if err != nil || len(log.Lines) != 2 || log.Cursor != cursor {
		t.Fatalf("%+v %v", log, err)
	}
	answer = ""
	if log, err = p.Logs(context.Background(), w, "server", cursor); err != nil || len(log.Lines) != 0 || log.Cursor != cursor || !m.called("--after-cursor="+cursor) {
		t.Fatalf("%+v %v", log, err)
	}
	answer = "-- cursor: --flag"
	if log, _ = p.Logs(context.Background(), w, "server", ""); log.Cursor != "" || len(log.Lines) != 1 {
		t.Fatalf("a program wrote a cursor: %+v", log)
	}
	for _, bad := range []string{"--file=/etc/passwd", "s=1 --root=/", "s=1\n", strings.Repeat("a=b;", 200) + "a=b"} {
		if _, err := p.Logs(context.Background(), w, "server", bad); err == nil {
			t.Errorf("%q was accepted", bad)
		}
	}
	if _, err := p.Logs(context.Background(), w, "other", ""); err == nil {
		t.Error("read the log of something else")
	}
}

func TestReveal(t *testing.T) {
	w := sample()
	w.Containers[0].Secrets = []SecretRef{{Env: "A", Name: "a"}}
	value := "two\nlines\n\n"
	p := &podman{pipe: pipeOf(func(line string) (string, error) {
		if !strings.HasSuffix(line, "orbit-wl_0123456789ab-secret-a") {
			return "", errors.New("something else")
		}
		return value, nil
	})}
	got, err := p.Reveal(context.Background(), w)
	if err != nil || got["a"] != "two\nlines\n" {
		t.Fatalf("%q %v", got, err)
	}
	if value = "\n"; true {
		if _, err := p.Reveal(context.Background(), w); err == nil {
			t.Fatal("an empty secret would be sent")
		}
	}
}

package pause

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestWhatHappenedSinceTheLastSignOfLife(t *testing.T) {
	now := time.Now()
	ago := func(m int) time.Time { return now.Add(-time.Duration(m) * time.Minute) }
	cases := []struct {
		name        string
		was         state
		boot        time.Time
		noSignals   bool
		end         *ending
		kind, cause string
	}{
		{name: "first start"},
		{name: "a moment ago", was: state{Alive: now.Add(-5 * time.Second), Stopped: true}, boot: ago(600)},
		{name: "restarted", was: state{Alive: ago(3), Stopped: true}, boot: ago(2), kind: Restart, cause: CauseCommand},
		{name: "shut down", was: state{Alive: ago(90), Stopped: true}, boot: ago(2), kind: Shutdown, cause: CauseCommand},
		{name: "power cut", was: state{Alive: ago(90)}, boot: ago(2), kind: Crash},
		{name: "only the agent", was: state{Alive: ago(9), Stopped: true}, boot: ago(600), kind: Agent},
		{name: "update of the agent", was: state{Alive: ago(9), Stopped: true, Update: true}, boot: ago(600), kind: Agent, cause: CauseUpdate},
		{name: "Windows, no record", was: state{Alive: ago(90)}, boot: ago(2), noSignals: true, kind: Off},
		{name: "Windows update", was: state{Alive: ago(4)}, boot: ago(1), noSignals: true, end: &ending{clean: true, cause: CauseUpdate}, kind: Restart, cause: CauseUpdate},
		{name: "Windows, fast startup", was: state{Alive: ago(90)}, boot: ago(6000), noSignals: true, end: &ending{clean: true}, kind: Shutdown, cause: CauseCommand},
		{name: "Windows, power cut", was: state{Alive: ago(90)}, boot: ago(2), noSignals: true, end: &ending{}, kind: Crash},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "p.json")
			if !c.was.Alive.IsZero() {
				raw, _ := json.Marshal(c.was)
				_ = os.WriteFile(path, raw, 0o600)
			}
			w := New(path, func(context.Context) time.Time { return c.boot })
			w.signals = !c.noSignals
			w.cause = func(context.Context, time.Time) (string, string) { return CauseCommand, "sam" }
			w.ended = func(context.Context, time.Time, time.Time) (ending, bool) {
				if c.end == nil {
					return ending{}, false
				}
				return *c.end, true
			}
			w.begin(context.Background(), now)
			got := w.Recent()
			if c.kind == "" {
				if len(got) != 0 {
					t.Fatalf("%+v", got)
				}
				return
			}
			if len(got) != 1 || got[0].Kind != c.kind || got[0].Cause != c.cause || !got[0].From.Equal(c.was.Alive) {
				t.Fatalf("%+v", got)
			}
		})
	}
}

func TestConnectionAndNotesSurvive(t *testing.T) {
	path := filepath.Join(t.TempDir(), "p.json")
	boot := func(context.Context) time.Time { return time.Now().Add(-time.Hour) }
	w := New(path, boot)
	now := time.Now()
	w.begin(context.Background(), now)
	w.Lost(now)
	w.Lost(now.Add(time.Minute)) // the first one counts
	w.Reached(now.Add(10 * time.Second))
	if len(w.Recent()) != 0 {
		t.Error("a short interruption is not a pause")
	}
	w.Lost(now)
	w.Reached(now.Add(2 * time.Minute))
	w.Reached(now.Add(9 * time.Minute))
	select {
	case <-w.Changed():
	default:
		t.Error("no signal")
	}
	w.Stop(true)
	again := New(path, boot)
	again.begin(context.Background(), time.Now())
	if got := again.Recent(); len(got) != 1 || got[0].Kind != Connection || got[0].To.Sub(got[0].From) != 2*time.Minute {
		t.Fatalf("%+v", got)
	}
}

func TestParseJournal(t *testing.T) {
	end := time.Unix(1800000000, 0)
	cases := []struct{ name, out, cause, by string }{
		{"typed", "1799999999.5 host sudo[1]:      sam : TTY=pts/0 ; PWD=/ ; USER=root ; COMMAND=/usr/sbin/reboot now", CauseCommand, "sam"},
		{"systemctl", "1799999999.5 host sudo[1]:  sam : PWD=/ ; USER=root ; COMMAND=/usr/bin/systemctl reboot", CauseCommand, "sam"},
		{"another command", "1799999999.5 host sudo[1]:  sam : PWD=/ ; USER=root ; COMMAND=/usr/bin/systemctl restart nginx", "", ""},
		{"an hour before", "1799996400.0 host sudo[1]:  sam : PWD=/ ; USER=root ; COMMAND=/usr/sbin/reboot", "", ""},
		{"button", "1799999990.0 host systemd-logind[9]: Power key pressed short.", CausePowerButton, ""},
		{"newest first", "1799999999.5 host sudo[1]:  sam : PWD=/ ; USER=root ; COMMAND=/usr/sbin/reboot\n1799999950.0 host systemd-logind[9]: Power key pressed short.", CauseCommand, "sam"},
		{"nothing", "", "", ""},
	}
	for _, c := range cases {
		if cause, by := parseJournal(c.out, end); cause != c.cause || by != c.by {
			t.Errorf("%s: %q %q", c.name, cause, by)
		}
	}
}

func TestParseWindowsEvents(t *testing.T) {
	event := func(provider, id, at, data string) string {
		return `<Event xmlns='http://schemas.microsoft.com/win/2004/08/events/event'><System><Provider Name='` + provider + `'/><EventID Qualifiers='32768'>` + id +
			`</EventID><TimeCreated SystemTime='` + at + `'/></System><EventData>` + data + "</EventData></Event>\r\n"
	}
	from := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	to := from.Add(time.Hour)
	user := event("User32", "1074", "2026-12-01T10:00:05.1234567Z", `<Data Name='param1'>C:\Windows\explorer.exe (PC)</Data><Data Name='param3'>Geplant `+"\xfc"+`</Data><Data Name='param7'>PC\sam</Data>`)
	update := event("User32", "1074", "2026-12-01T10:00:05Z", `<Data Name='param1'>C:\Windows\servicing\TrustedInstaller.exe (PC)</Data><Data Name='param7'>NT AUTHORITY\SYSTEM</Data>`)
	old := event("User32", "1074", "2026-11-30T10:00:05Z", "")
	cut := event("Microsoft-Windows-Kernel-Power", "41", "2026-12-01T10:59:30Z", `<Data Name='BugcheckCode'>0</Data>`)
	cases := []struct {
		name, out string
		want      ending
		known     bool
	}{
		{"by a person", old + user, ending{true, CauseCommand, "sam"}, true},
		{"by an update", update, ending{true, CauseUpdate, ""}, true},
		{"power cut", cut + old, ending{}, true},
		{"older ones only", old, ending{}, false},
		{"no output", "", ending{}, false},
	}
	for _, c := range cases {
		if got, known := parseWindowsEvents(c.out, from, to); got != c.want || known != c.known {
			t.Errorf("%s: %+v %v", c.name, got, known)
		}
	}
}

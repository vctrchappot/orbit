package services

import (
	"encoding/binary"
	"net"
	"slices"
	"testing"
	"time"
)

func TestWithProcsFollowsTheParents(t *testing.T) {
	at := time.Date(2026, 12, 20, 8, 0, 0, 0, time.UTC)
	procs := map[int]proc{
		1:  {since: at},
		10: {parent: 1, memory: 100, since: at.Add(time.Minute)},  // the service
		11: {parent: 10, memory: 20, since: at.Add(time.Hour)},    // its child
		12: {parent: 11, memory: 3, since: at.Add(time.Hour)},     // and grandchild
		13: {parent: 10, memory: 500, since: at.Add(time.Second)}, // older than its "parent": the number was used again
		20: {parent: 1, memory: 700, since: at},
		30: {parent: 31, since: at}, 31: {parent: 30, since: at}, // a loop
	}
	listeners := []listener{{pid: 12, port: 8090, local: true}, {pid: 10, port: 8090}, {pid: 11, port: 9000, local: true}, {pid: 13, port: 1}, {pid: 20, port: 2}, {pid: 30, port: 3}, {pid: 99, port: 4}}
	units, ports := withProcs([]Unit{{ID: "panel"}, {ID: "idle"}}, map[int]string{10: "false/panel"}, procs, listeners)
	if u := units[0]; u.MemoryBytes != 123 || u.Since != "2026-12-20T08:01:00Z" {
		t.Errorf("%+v", u)
	}
	if u := units[1]; u.MemoryBytes != 0 || u.Since != "" {
		t.Errorf("%+v", u)
	}
	if want := []Port{{Port: 8090}, {Port: 9000, Local: true}}; len(ports) != 1 || !slices.Equal(ports["false/panel"], want) {
		t.Errorf("%+v", ports)
	}
}

func TestParseLaunchctl(t *testing.T) {
	want := []launchJob{{"org.example.panel", 583, 0}, {"org.example.broken", 0, 78}, {"org.example.ended", 0, -15}}
	for name, out := range map[string]string{
		"print": "system = {\n\ttype = system\n\tservices = {\n\t\t     468      - \tcom.apple.lskdd\n\t\t     583      - \torg.example.panel\n\t\t       -     78 \torg.example.broken\n\t\t       -    -15 \torg.example.ended\n\t}\n\tendpoints = {\n\t\t 7 - \torg.example.no\n\t}\n}",
		"list":  "PID\tStatus\tLabel\n583\t0\torg.example.panel\n-\t78\torg.example.broken\n-\t-15\torg.example.ended\n9\t0\tapplication.org.example.app.1.2\n-\t0\tcom.apple.x",
	} {
		if got := parseLaunchctl(out); !slices.Equal(got, want) {
			t.Errorf("%s: %+v", name, got)
		}
	}
}

func TestLaunchUnit(t *testing.T) {
	yes, no := func() bool { return true }, func() bool { return false }
	for _, tc := range []struct {
		job       launchJob
		byHand    bool
		keepAlive func() bool
		state     string // "" when it is not worth telling
		main      bool
	}{
		{launchJob{"homebrew.mxcl.grafana", 5, 0}, true, no, StatusRunning, true},
		{launchJob{"org.example.helper", 5, 0}, false, no, StatusRunning, false},
		{launchJob{"io.computehub.agent", 5, 0}, true, no, StatusRunning, false},
		{launchJob{"org.example.panel", 0, 1}, true, yes, StateFailed, true},
		{launchJob{"org.example.nightly", 0, 1}, true, no, "", false},
		{launchJob{"org.example.panel", 0, -15}, true, yes, "", false},
		{launchJob{"org.example.panel", 0, 0}, true, yes, "", false},
	} {
		u, ok := launchUnit(tc.job, false, tc.byHand, tc.keepAlive)
		if ok != (tc.state != "") || ok && (u.State != tc.state || u.Main != tc.main) {
			t.Errorf("%+v: %+v %v", tc.job, u, ok)
		}
	}
}

func TestParseProcs(t *testing.T) {
	got := parseProcs("    1     0  26304 Sat Dec 12 10:10:33 2026\n  325     1  2 Sat Dec  5 01:02:03 2026    \nbad line")
	if len(got) != 2 || got[325] != (proc{parent: 1, memory: 2048, since: time.Date(2026, 12, 5, 1, 2, 3, 0, time.UTC)}) {
		t.Errorf("%+v", got)
	}
}

func TestParsePcblist(t *testing.T) {
	le := binary.LittleEndian
	record := func(kind uint32, size int, fill func(r []byte)) []byte {
		r := make([]byte, (size+7)&^7)
		le.PutUint32(r, uint32(size))
		le.PutUint32(r[4:], kind)
		fill(r)
		return r
	}
	socket := func(port uint16, ip string, last, effective, state uint32) []byte {
		b := record(0x010, 104, func(r []byte) {
			binary.BigEndian.PutUint16(r[18:], port)
			r[44] = 2
			copy(r[64:80], net.ParseIP(ip).To16())
			if net.ParseIP(ip).To4() != nil {
				r[44] = 1
				copy(r[64:76], make([]byte, 12))
			}
		})
		b = append(b, record(0x001, 100, func(r []byte) { le.PutUint32(r[68:], last); le.PutUint32(r[72:], effective) })...)
		b = append(b, record(0x002, 28, func([]byte) {})...)
		return append(b, record(0x020, 204, func(r []byte) { le.PutUint32(r[36:], state) })...)
	}
	b := record(0, 24, func([]byte) {})
	le.PutUint32(b, 24)
	b = append(b, socket(8090, "0.0.0.0", 7, 0, 1)...)
	b = append(b, socket(7000, "127.0.0.1", 7, 8, 1)...)
	b = append(b, socket(7001, "::1", 9, 9, 1)...)
	b = append(b, socket(50000, "10.0.0.2", 9, 9, 4)...) // a connection
	want := []listener{{7, 8090, false}, {8, 7000, true}, {9, 7001, true}}
	if got := parsePcblist(b); !slices.Equal(got, want) {
		t.Errorf("%+v", got)
	}
	for n := range b { // cut off anywhere, it must not fail
		parsePcblist(b[:n])
	}
}

func TestParseWindowsListeners(t *testing.T) {
	got := parseWindowsListeners("\r\nAktive Verbindungen\r\n\r\n  Proto  Lokale Adresse  Remoteadresse  Status  PID\r\n" +
		"  TCP    0.0.0.0:8090   0.0.0.0:0   ABHÖREN   1234\r\n  TCP    [::1]:7000   [::]:0   ABHÖREN   5\r\n" +
		"  TCP    10.0.0.2:50000   10.0.0.9:443   HERGESTELLT   6\r\n  UDP    0.0.0.0:53   *:*   7\r\n")
	if want := []listener{{1234, 8090, false}, {5, 7000, true}}; !slices.Equal(got, want) {
		t.Errorf("%+v", got)
	}
}

func TestWinUnit(t *testing.T) {
	programs := []string{`C:\Program Files`, `C:\Program Files (x86)`, `C:\ProgramData`, ""}
	for _, tc := range []struct {
		s     winService
		state string
		main  bool
	}{
		{winService{name: "Panel", command: `"C:\Panel\panel.exe" run`, running: true}, StatusRunning, true},
		{winService{name: "Updater", command: `"C:\Program Files\Some\up.exe"`, running: true}, StatusRunning, false},
		{winService{name: "Updater", command: `C:\Program Files\Some\up.exe`, automatic: true, exitCode: 1067}, StateFailed, true},
		{winService{name: "Updater", command: `C:\Program Files\Some\up.exe`, automatic: true, exitCode: neverStarted}, StatusStopped, false},
		{winService{name: "Updater", command: `C:\Program Files\Some\up.exe`, exitCode: 5}, "", false},
		{winService{name: "Spooler", command: `C:\WINDOWS\System32\spoolsv.exe`, running: true}, "", false},
		{winService{name: "Spooler", command: `%SystemRoot%\system32\svchost.exe -k x`, running: true}, "", false},
		{winService{name: "Driver", command: `\??\C:\Windows\x.exe`, running: true}, "", false},
		{winService{name: "WinDefend", command: `"C:\ProgramData\Microsoft\Windows Defender\Platform\4\MsMpEng.exe"`, running: true}, "", false},
		{winService{name: "Hidden", running: true}, "", false},
		{winService{name: "Tailscale", command: `D:\Tailscale\tailscaled.exe`, running: true}, StatusRunning, false},
	} {
		u, ok := winUnit(tc.s, `C:\Windows`, programs)
		if ok != (tc.state != "") || ok && (u.State != tc.state || u.Main != tc.main) {
			t.Errorf("%+v: %+v %v", tc.s, u, ok)
		}
	}
}

func TestStoppedUnitsStayInTheList(t *testing.T) {
	var s seenUnits
	panel := Unit{ID: "panel", Name: "Panel", Main: true, State: StatusRunning}
	mine := Unit{ID: "notes", Name: "Notes", Main: true, User: true, State: StatusRunning}
	if got := s.withStopped([]Unit{panel, mine, {ID: "helper", State: StatusRunning}}); len(got) != 3 {
		t.Errorf("%+v", got)
	}
	got := s.withStopped([]Unit{{ID: "agent", User: true, State: StatusRunning}})
	if len(got) != 3 || got[1].State != StatusStopped || got[2].State != StatusStopped {
		t.Errorf("%+v", got)
	}
	// Nothing of the account: it could not be read.
	if got := s.withStopped(nil); len(got) != 1 || got[0].ID != "panel" || got[0].State != StatusStopped {
		t.Errorf("%+v", got)
	}
	if got := s.withStopped([]Unit{panel}); len(got) != 1 || got[0].State != StatusRunning {
		t.Errorf("%+v", got)
	}
}

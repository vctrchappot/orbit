package services

// macOS and Windows name the process behind a port, not its service. The parents
// of that process lead to the service.

import (
	"cmp"
	"encoding/binary"
	"net"
	"slices"
	"strconv"
	"strings"
	"time"
)

type proc struct {
	parent int
	memory int64
	since  time.Time
}

type listener struct {
	pid, port int
	local     bool
}

func isLocal(host string) bool {
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// withProcs adds memory, start and ports to the units, by the process each of
// them runs as and what that process started.
func withProcs(units []Unit, mains map[int]string, procs map[int]proc, listeners []listener) ([]Unit, map[string][]Port) {
	owner := func(pid int) string {
		for range 32 { // a chain of parents never gets that long, a loop would
			if key, ok := mains[pid]; ok {
				return key
			}
			p, ok := procs[pid]
			// A number is used again: whoever is younger is not the parent.
			if parent := procs[p.parent]; !ok || p.parent <= 1 || parent.since.After(p.since) {
				return ""
			}
			pid = p.parent
		}
		return ""
	}
	memory, since := map[string]int64{}, map[string]time.Time{}
	for pid, p := range procs {
		if key := owner(pid); key != "" {
			memory[key] += p.memory
		}
	}
	for pid, key := range mains {
		since[key] = procs[pid].since
	}
	ports := map[string][]Port{}
	for _, l := range listeners {
		key := owner(l.pid)
		if key == "" {
			continue
		}
		if i := slices.IndexFunc(ports[key], func(p Port) bool { return p.Port == l.port }); i >= 0 {
			ports[key][i].Local = ports[key][i].Local && l.local
			continue
		}
		ports[key] = append(ports[key], Port{Port: l.port, Local: l.local})
	}
	for i := range units {
		key := unitKey(units[i].ID, units[i].User)
		units[i].MemoryBytes = memory[key]
		if at := since[key]; !at.IsZero() {
			units[i].Since = at.UTC().Format(time.RFC3339)
		}
	}
	return units, ports
}

// launchJob is a line of launchctl. PID is 0 when the job does not run.
type launchJob struct {
	label    string
	pid      int
	lastExit int
}

// parseLaunchctl reads the services of `launchctl print system` as well as
// `launchctl list`: both have the process, the last exit and the label.
func parseLaunchctl(out string) []launchJob {
	jobs := []launchJob{}
	if _, rest, ok := strings.Cut(out, "\tservices = {"); ok {
		out, _, _ = strings.Cut(rest, "\n\t}")
	}
	for _, line := range strings.Split(out, "\n") {
		f := strings.Fields(line)
		// Apps a person opened are jobs too, but nothing the system keeps running.
		if len(f) != 3 || f[0] == "PID" || strings.HasPrefix(f[2], "com.apple.") || strings.HasPrefix(f[2], "application.") {
			continue
		}
		j := launchJob{label: f[2]}
		if f[0] != "-" {
			pid, err := strconv.Atoi(f[0])
			if err != nil {
				continue
			}
			j.pid = pid
		}
		j.lastExit, _ = strconv.Atoi(f[1])
		jobs = append(jobs, j)
	}
	return jobs
}

// launchUnit judges a job. byHand: its file is outside macOS itself. keepAlive is
// only asked for a job that ended with an error, others may simply have no work.
func launchUnit(j launchJob, user, byHand bool, keepAlive func() bool) (Unit, bool) {
	u := Unit{ID: j.label, Name: strings.TrimPrefix(j.label, "homebrew.mxcl."), User: user, State: StatusRunning}
	if j.pid == 0 {
		// Below zero is a signal: somebody ended it.
		if !byHand || j.lastExit <= 0 || !keepAlive() {
			return u, false
		}
		u.State = StateFailed
	}
	u.Main = byHand && !ownUnits.MatchString(u.ID) && !systemUnits.MatchString(u.ID)
	return u, true
}

// parseProcs reads `ps -axo pid=,ppid=,rss=,lstart=` in the C locale and UTC.
func parseProcs(out string) map[int]proc {
	procs := map[int]proc{}
	for _, line := range strings.Split(out, "\n") {
		f := strings.Fields(line)
		if len(f) != 8 {
			continue
		}
		pid, err1 := strconv.Atoi(f[0])
		parent, err2 := strconv.Atoi(f[1])
		kib, err3 := strconv.ParseInt(f[2], 10, 64)
		at, err4 := time.Parse("Mon Jan 2 15:04:05 2006", strings.Join(f[3:], " "))
		if cmp.Or(err1, err2, err3, err4) == nil {
			procs[pid] = proc{parent: parent, memory: kib << 10, since: at}
		}
	}
	return procs
}

// parsePcblist reads the TCP sockets of macOS from the kernel, sysctl
// net.inet.tcp.pcblist_n. It is a head and then records of a length and a kind;
// several of them describe one socket: its process, its address and its state.
// The layout is that of xsocket_n, xinpcb_n and xtcpcb_n in Apple's xnu.
func parsePcblist(b []byte) []listener {
	const (
		kindSocket, kindAddress, kindState = 0x001, 0x010, 0x020
		stateListen                        = 1
	)
	le := binary.LittleEndian
	found := []listener{}
	if len(b) < 4 {
		return found
	}
	l, known := listener{}, false
	for at := int(le.Uint32(b)); at > 0 && at+8 <= len(b); {
		size := int(le.Uint32(b[at:]))
		if size < 8 || at+size > len(b) {
			break
		}
		r := b[at : at+size]
		switch kind := le.Uint32(r[4:]); {
		case kind == kindAddress && size >= 80:
			var ip net.IP = r[64:80]
			if r[44]&1 != 0 { // IPv4, in the last four bytes
				ip = r[76:80]
			}
			l, known = listener{port: int(binary.BigEndian.Uint16(r[18:])), local: ip.IsLoopback()}, true
		case kind == kindSocket && size >= 76:
			l.pid = int(le.Uint32(r[72:])) // for whom it was opened
			if l.pid == 0 {
				l.pid = int(le.Uint32(r[68:]))
			}
		case kind == kindState && size >= 40:
			if known && le.Uint32(r[36:]) == stateListen && l.port > 0 {
				found = append(found, l)
			}
			l, known = listener{}, false
		}
		at += (size + 7) &^ 7
	}
	return found
}

// parseWindowsListeners reads `netstat -ano`. The state is in the language of the
// system, but only what listens has port 0 on the other side.
func parseWindowsListeners(out string) []listener {
	found := []listener{}
	for _, line := range strings.Split(out, "\n") {
		f := strings.Fields(line)
		if len(f) < 5 || f[0] != "TCP" || !strings.HasSuffix(f[2], ":0") {
			continue
		}
		host, port, err := net.SplitHostPort(f[1])
		n, err2 := strconv.Atoi(port)
		pid, err3 := strconv.Atoi(f[len(f)-1])
		if cmp.Or(err, err2, err3) != nil {
			continue
		}
		host, _, _ = strings.Cut(host, "%")
		found = append(found, listener{pid: pid, port: n, local: isLocal(host)})
	}
	return found
}

// winService is what Windows says about a service.
type winService struct {
	name, display, command string
	running, automatic     bool
	pid                    int
	exitCode               uint32
}

const neverStarted = 1077 // ERROR_SERVICE_NEVER_STARTED

// winUnit judges a service. Those that Windows itself brings are left out: there
// are more than a hundred. dirs are the folders of Windows and of programs.
func winUnit(s winService, windowsDir string, programDirs []string) (Unit, bool) {
	file := strings.ToLower(strings.TrimPrefix(strings.TrimLeft(s.command, `" `), `\??\`))
	windowsDir = strings.ToLower(windowsDir)
	under := func(dir string) bool {
		dir = strings.ToLower(strings.TrimRight(dir, `\`))
		return dir != "" && strings.HasPrefix(file, dir+`\`)
	}
	if file == "" || under(windowsDir) || strings.HasPrefix(file, `%systemroot%`) || strings.HasPrefix(file, `system32\`) || strings.Contains(file, `\windows defender`) {
		return Unit{}, false
	}
	u := Unit{ID: s.name, Name: cmp.Or(s.display, s.name), State: StatusRunning}
	if !s.running {
		if !s.automatic {
			return u, false // starts when it is needed
		}
		u.State = StatusStopped
		if s.exitCode != 0 && s.exitCode != neverStarted {
			u.State = StateFailed
		}
	}
	// Programs bring helpers and updaters. Those get interesting with a port; a
	// service in a folder of its own was set up by a person.
	own := !slices.ContainsFunc(programDirs, under)
	u.Main = (own || u.State == StateFailed) && !ownUnits.MatchString(u.ID) && !systemUnits.MatchString(u.ID)
	return u, true
}

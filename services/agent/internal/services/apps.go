package services

// Applications and system services the device's owner registered locally. The
// control plane can only start and stop entries of this list by id; it can never
// supply a program path or arguments.

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// App is one registered program (Path) or system service (Unit).
type App struct {
	ID   string   `json:"id"`
	Name string   `json:"name"`
	Path string   `json:"path,omitempty"`
	Args []string `json:"args,omitempty"`
	// Unit is a systemd user unit, a launchd label or a Windows service name.
	Unit string `json:"unit,omitempty"`
	// Port, when set, must answer on localhost for the entry to count as running.
	Port int `json:"port,omitempty"`

	// also lists further executables of a recognised program.
	also []string
}

// AppState is what is reported about a registered entry.
type AppState struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Kind  string `json:"kind"` // "app" or "unit"
	State string `json:"state"`
	Port  int    `json:"port,omitempty"`
}

var appIDRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,39}$`)

// AppID derives the stable id of an entry from its name.
func AppID(name string) string {
	id := strings.Trim(regexp.MustCompile(`[^a-z0-9]+`).ReplaceAllString(strings.ToLower(name), "-"), "-")
	if len(id) > 40 {
		id = strings.Trim(id[:40], "-")
	}
	return id
}

// Process is one running program.
type Process struct {
	PID         int      `json:"pid"`
	Name        string   `json:"name"`
	Own         bool     `json:"own"` // started by the user the agent runs as
	MemoryBytes int64    `json:"memory_bytes,omitempty"`
	CPUPercent  *float64 `json:"cpu_percent,omitempty"`

	path string
	args []string
}

// matches reports whether this process is the registered program.
func (p Process) matches(a App) bool {
	if a.Path == "" {
		return false
	}
	// With arguments, the same program doing something else is not the entry:
	// registering "python server.py" must never touch other Python processes.
	if len(a.Args) > 0 && !strings.HasSuffix(a.Path, ".app") {
		line := " " + strings.Join(p.args, " ") + " "
		for _, arg := range a.Args {
			if !strings.Contains(line, " "+arg+" ") && !strings.Contains(line, `"`+arg+`"`) {
				return false
			}
		}
	}
	if p.path != "" && slices.ContainsFunc(a.also, func(s string) bool { return samePath(s, p.path) }) {
		return true
	}
	same := func(s string) bool { return samePath(s, a.Path) }
	if strings.HasSuffix(a.Path, ".app") {
		prefix := strings.TrimSuffix(a.Path, "/") + "/Contents/MacOS/"
		return strings.HasPrefix(p.path, prefix) || (len(p.args) > 0 && strings.HasPrefix(p.args[0], prefix))
	}
	// The second argument covers scripts run by an interpreter.
	return same(p.path) || (len(p.args) > 0 && same(p.args[0])) || (len(p.args) > 1 && same(p.args[1]))
}

func (p *Prober) appState(ctx context.Context, a App, procs []Process) AppState {
	s := AppState{ID: a.ID, Name: a.Name, Kind: "app", Port: a.Port, State: StatusStopped}
	if a.Unit != "" {
		s.Kind, s.State = "unit", unitState(ctx, a.Unit)
		return s
	}
	running := slices.ContainsFunc(procs, func(pr Process) bool { return pr.matches(a) })
	if a.Port > 0 {
		running = tcpOpen(ctx, "127.0.0.1:"+strconv.Itoa(a.Port), time.Second)
	}
	switch {
	case running:
		s.State = StatusRunning
	case !fileExists(a.Path) && !dirExists(a.Path):
		s.State = StatusNotInstalled
	}
	return s
}

func (p *Prober) probeApps(ctx context.Context) Service {
	s := Service{ID: "app", Name: "Applications", Status: StatusNotInstalled}
	apps := p.allApps()
	if len(apps) == 0 {
		return s
	}
	procs, _ := Processes(ctx)
	fillArgs(ctx, procs, apps)
	running := 0
	for _, a := range apps {
		st := p.appState(ctx, a, procs)
		if st.State == StatusRunning {
			running++
		}
		s.Apps = append(s.Apps, st)
	}
	s.Status, s.Detail = StatusRunning, fmt.Sprintf("%d of %d running", running, len(apps))
	if p.allowControl {
		s.Controls = []string{CtlStart, CtlStop, CtlRestart}
	} else {
		s.ControlNote = "Read-only. Start the agent with --allow-service-control to manage them."
	}
	return s
}

// appLifecycle succeeds only when the wanted state is observed afterwards.
func (p *Prober) appLifecycle(ctx context.Context, actionType, id string) (string, string) {
	apps := p.allApps()
	i := slices.IndexFunc(apps, func(a App) bool { return a.ID == id })
	if i < 0 {
		return "failed", "This application is neither registered nor recognised on the device"
	}
	a := apps[i]
	running := func(ctx context.Context) bool {
		procs, _ := Processes(ctx)
		fillArgs(ctx, procs, []App{a})
		return p.appState(ctx, a, procs).State == StatusRunning
	}
	stop := func() error {
		if a.Unit != "" {
			return unitControl(ctx, a.Unit, CtlStop)
		}
		procs, err := Processes(ctx)
		if err != nil {
			return err
		}
		fillArgs(ctx, procs, []App{a})
		var errs []error
		found := false
		for _, pr := range procs {
			if pr.matches(a) {
				found = true
				errs = append(errs, terminate(ctx, pr.PID))
			}
		}
		if !found && a.Port > 0 && running(ctx) {
			return errors.New("something answers on its port, but it is not the registered program")
		}
		return errors.Join(errs...)
	}
	start := func() error {
		if a.Unit != "" {
			return unitControl(ctx, a.Unit, CtlStart)
		}
		if running(ctx) {
			return nil
		}
		return launch(ctx, a)
	}

	op := verb(actionType)
	if op == CtlStop || op == CtlRestart {
		if err := stop(); err != nil {
			return "failed", "Could not stop " + a.Name + ": " + err.Error()
		}
		if !waitFor(ctx, 30*time.Second, false, running) {
			return "failed", a.Name + " is still running"
		}
		if op == CtlStop {
			return "succeeded", a.Name + " stopped"
		}
	}
	if err := start(); err != nil {
		return "failed", "Could not start " + a.Name + ": " + err.Error()
	}
	if !waitFor(ctx, 60*time.Second, true, running) {
		return "failed", a.Name + " was started but did not come up"
	}
	return "succeeded", a.Name + " is running"
}

// stopProcess ends a process of the agent's own user, identified by pid and name
// so a reused pid is never hit.
func stopProcess(ctx context.Context, target string) (string, string) {
	pidText, name, _ := strings.Cut(target, ":")
	pid, err := strconv.Atoi(pidText)
	if err != nil {
		return "failed", "Invalid process"
	}
	procs, err := Processes(ctx)
	if err != nil {
		return "failed", err.Error()
	}
	for _, p := range procs {
		if p.PID != pid {
			continue
		}
		switch {
		case p.Name != name:
			return "failed", "That process has ended; another one has its number now"
		case !p.Own:
			return "failed", name + " belongs to another user"
		case isSelf(pid):
			return "failed", "The agent does not stop itself"
		}
		if err := terminate(ctx, pid); err != nil {
			return "failed", "Could not stop " + name + ": " + err.Error()
		}
		return "succeeded", "Asked " + name + " to quit"
	}
	return "succeeded", name + " is no longer running"
}

// TopProcesses returns the programs using the most memory.
func TopProcesses(ctx context.Context, limit int) ([]Process, error) {
	procs, err := Processes(ctx)
	if err != nil {
		return nil, err
	}
	slices.SortFunc(procs, func(a, b Process) int { return int(b.MemoryBytes - a.MemoryBytes) })
	return procs[:min(limit, len(procs))], nil
}

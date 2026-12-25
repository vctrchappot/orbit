package workloads

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/vctr/compute-hub/services/agent/internal/sysexec"
)

// Info is what the account of this agent can do.
type Info struct {
	Runtime  string
	MemoryMB int
	CPUs     int
}

// State is what really runs. The names of the states are part of the protocol.
type State struct {
	State       string
	Message     string
	MemoryBytes int64
	StartedAt   *time.Time
}

// engine runs workloads. Podman with systemd is the only one until a device
// needs another.
type engine interface {
	Info(ctx context.Context) (Info, error)
	// Start makes the workload run as described. Nothing happens to one that
	// already does.
	Start(ctx context.Context, w Workload, progress func(state string)) error
	Stop(ctx context.Context, w Workload) error
	// Remove deletes the workload, and its data only with DeleteData.
	Remove(ctx context.Context, w Workload) error
	State(ctx context.Context, w Workload) (State, error)
	Logs(ctx context.Context, w Workload, container string) ([]string, error)
}

// podman writes Quadlet files and lets the account's systemd run them, so that
// containers do not depend on this program and come back after a reboot.
type podman struct {
	dir      string // of the Quadlet files
	memoryAt string // the limit of the whole account
	run      func(ctx context.Context, timeout time.Duration, program string, args ...string) (string, error)
}

func newPodman(home string) *podman {
	return &podman{
		dir:      filepath.Join(home, ".config", "containers", "systemd"),
		memoryAt: fmt.Sprintf("/sys/fs/cgroup/user.slice/user-%d.slice/memory.max", os.Getuid()),
		run:      sysexec.Output,
	}
}

func (p *podman) systemctl(ctx context.Context, timeout time.Duration, args ...string) (string, error) {
	return p.run(ctx, timeout, "systemctl", append([]string{"--user"}, args...)...)
}

func (p *podman) Info(ctx context.Context) (Info, error) {
	if os.Getuid() == 0 {
		return Info{}, errors.New("workloads never run as root")
	}
	out, err := p.run(ctx, 20*time.Second, "podman", "version", "--format", "{{.Client.Version}}")
	if err != nil {
		return Info{}, errors.New("podman is not installed or does not work for this account: " + err.Error())
	}
	info := Info{Runtime: "podman " + out, CPUs: runtime.NumCPU()}
	if major, _ := strconv.Atoi(strings.SplitN(out, ".", 2)[0]); major < 5 {
		return info, errors.New("podman 5 or newer is needed, this is " + out)
	}
	// Without the account's own limit a workload could take what Orbit needs.
	raw, err := os.ReadFile(p.memoryAt)
	limit, parseErr := strconv.ParseInt(strings.TrimSpace(string(raw)), 10, 64)
	if err != nil || parseErr != nil {
		return info, errors.New("the memory limit of this account is missing; run the setup on the device again")
	}
	info.MemoryMB = int(limit >> 20)
	return info, nil
}

// write brings the files of one workload up to date. It reports whether any
// changed and tells systemd in that case.
func (p *podman) write(ctx context.Context, w Workload, files map[string]string) (bool, error) {
	if err := os.MkdirAll(p.dir, 0o700); err != nil {
		return false, err
	}
	changed := false
	for name, text := range files {
		path := filepath.Join(p.dir, name)
		if old, err := os.ReadFile(path); err == nil && string(old) == text {
			continue
		}
		// Quadlet ignores names it does not know, so a half-written file is harmless.
		if err := os.WriteFile(path+".new", []byte(text), 0o600); err != nil {
			return false, err
		}
		if err := os.Rename(path+".new", path); err != nil {
			return false, err
		}
		changed = true
	}
	old, err := p.files(w.ID)
	if err != nil {
		return false, err
	}
	for _, path := range old {
		if _, keep := files[filepath.Base(path)]; !keep {
			if err := os.Remove(path); err != nil {
				return false, err
			}
			changed = true
		}
	}
	if !changed {
		return false, nil
	}
	_, err = p.systemctl(ctx, time.Minute, "daemon-reload")
	return true, err
}

func (p *podman) files(id string) ([]string, error) {
	if !ValidID(id) {
		return nil, errors.New("invalid id")
	}
	base := filepath.Join(p.dir, baseName(id))
	a, err := filepath.Glob(base + ".*")
	b, err2 := filepath.Glob(base + "-*")
	return append(a, b...), errors.Join(err, err2)
}

func (p *podman) Start(ctx context.Context, w Workload, progress func(string)) error {
	files, err := Files(w)
	if err != nil {
		return err
	}
	// Downloading here and not in the unit: it can take long, and a wrong image
	// or a missing network gets a clear answer.
	for _, c := range w.Containers {
		if _, err := p.run(ctx, 30*time.Second, "podman", "image", "exists", c.Image); err == nil {
			continue
		}
		progress("downloading")
		if _, err := p.run(ctx, 45*time.Minute, "podman", "pull", "--quiet", c.Image); err != nil {
			return errors.New("the image could not be downloaded: " + err.Error())
		}
	}
	progress("starting")
	changed, err := p.write(ctx, w, files)
	if err != nil {
		return err
	}
	units := w.units()
	for _, unit := range units {
		if state, _ := p.systemctl(ctx, 20*time.Second, "show", "-P", "LoadState", unit); state != "loaded" {
			return errors.New("systemd did not accept the workload (" + unit + " is " + state + ")")
		}
	}
	_, _ = p.systemctl(ctx, 20*time.Second, append([]string{"reset-failed"}, append(units, networkUnit(w.ID))...)...)
	verb := "start"
	if changed {
		verb = "restart"
	}
	_, err = p.systemctl(ctx, time.Minute, append([]string{verb, "--no-block"}, units...)...)
	return err
}

// halt stops the containers. systemd may call that a failure: AppArmor on Ubuntu
// keeps Podman from ending its network helper. What counts is that they are gone.
func (p *podman) halt(ctx context.Context, w Workload) error {
	wait := time.Minute
	for _, c := range w.Containers {
		wait += time.Duration(c.StopSeconds+30) * time.Second
	}
	_, stopErr := p.systemctl(ctx, wait, append([]string{"stop"}, w.units()...)...)
	left, err := p.containers(ctx, w.ID)
	if err != nil {
		return errors.Join(err, stopErr)
	}
	for _, c := range left {
		if c.State == "running" || c.State == "stopping" {
			return errors.New("a container is still running; it will be tried again")
		}
	}
	return nil
}

func (p *podman) Stop(ctx context.Context, w Workload) error {
	files, err := Files(w) // without [Install], so it stays off after a reboot
	if err != nil {
		return err
	}
	if _, err := p.write(ctx, w, files); err != nil {
		return err
	}
	return p.halt(ctx, w)
}

func (p *podman) Remove(ctx context.Context, w Workload) error {
	if err := w.Validate(); err != nil {
		return err
	}
	if err := p.halt(ctx, w); err != nil {
		return err
	}
	others := []string{networkUnit(w.ID)}
	for _, v := range w.volumes() {
		others = append(others, volumeUnit(w.ID, v))
	}
	_, _ = p.systemctl(ctx, time.Minute, append([]string{"stop"}, others...)...)
	if _, err := p.write(ctx, w, nil); err != nil {
		return err
	}
	_, _ = p.systemctl(ctx, 20*time.Second, append([]string{"reset-failed"}, append(others, w.units()...)...)...)
	for _, c := range w.Containers {
		if _, err := p.run(ctx, time.Minute, "podman", "rm", "--force", "--ignore", containerName(w.ID, c.Name)); err != nil {
			return errors.New("a container could not be removed: " + err.Error())
		}
	}
	gone := func(kind, name string) error {
		if _, err := p.run(ctx, 30*time.Second, "podman", kind, "exists", name); err != nil {
			return nil
		}
		if _, err := p.run(ctx, 5*time.Minute, "podman", kind, "rm", name); err != nil {
			return fmt.Errorf("the %s could not be deleted: %w", kind, err)
		}
		return nil
	}
	if err := gone("network", baseName(w.ID)); err != nil {
		return err
	}
	if w.DeleteData {
		for _, v := range w.volumes() {
			if err := gone("volume", volumeName(w.ID, v)); err != nil {
				return err
			}
		}
	}
	for _, c := range w.Containers {
		// Fails while another workload uses the image, which is just right.
		_, _ = p.run(ctx, 5*time.Minute, "podman", "image", "rm", c.Image)
	}
	return nil
}

type podmanContainer struct {
	Names     []string `json:"Names"`
	State     string   `json:"State"`
	Status    string   `json:"Status"`
	StartedAt int64    `json:"StartedAt"`
}

func (p *podman) containers(ctx context.Context, id string) ([]podmanContainer, error) {
	out, err := p.run(ctx, time.Minute, "podman", "ps", "--all", "--filter", "label="+labelKey+"="+id, "--format", "json")
	if err != nil {
		return nil, errors.New("podman did not answer: " + err.Error())
	}
	var list []podmanContainer
	if out == "" {
		return nil, nil
	}
	if err := json.Unmarshal([]byte(out), &list); err != nil {
		return nil, errors.New("podman's answer was not readable")
	}
	return list, nil
}

func (p *podman) State(ctx context.Context, w Workload) (State, error) {
	list, err := p.containers(ctx, w.ID)
	if err != nil {
		return State{}, err
	}
	out, err := p.systemctl(ctx, 20*time.Second, append([]string{"show", "-p", "Id,ActiveState,SubState,Result,NRestarts,MemoryCurrent"}, w.units()...)...)
	if err != nil {
		return State{}, errors.New("systemd did not answer: " + err.Error())
	}
	return judge(w, list, parseUnits(out)), nil
}

type unitState struct {
	active, sub, result string
	restarts            int
	memory              int64
}

// parseUnits reads "systemctl show" for several units.
func parseUnits(out string) map[string]unitState {
	units := map[string]unitState{}
	for _, block := range strings.Split(strings.ReplaceAll(out, "\r", ""), "\n\n") {
		v := map[string]string{}
		for _, line := range strings.Split(block, "\n") {
			if key, value, ok := strings.Cut(line, "="); ok {
				v[key] = value
			}
		}
		restarts, _ := strconv.Atoi(v["NRestarts"])
		memory, _ := strconv.ParseInt(v["MemoryCurrent"], 10, 64) // "[not set]" is 0
		units[v["Id"]] = unitState{v["ActiveState"], v["SubState"], v["Result"], restarts, memory}
	}
	return units
}

// severity orders the states of single containers: the worst one is the state
// of the workload.
var severity = []string{"running", "stopped", "stopping", "starting", "unhealthy", "failed"}

func judge(w Workload, list []podmanContainer, units map[string]unitState) State {
	worst := State{State: severity[0]}
	var memory int64
	var started *time.Time
	for _, c := range w.Containers {
		u := units[containerUnit(w.ID, c.Name)]
		var box podmanContainer
		if i := slices.IndexFunc(list, func(p podmanContainer) bool {
			return slices.Contains(p.Names, containerName(w.ID, c.Name))
		}); i >= 0 {
			box = list[i]
		}
		s := State{}
		switch {
		case u.active == "active" && strings.Contains(box.Status, "(unhealthy)"):
			s.State, s.Message = "unhealthy", "It runs but does not answer its health check"
		case u.active == "active" && box.State == "running":
			s.State = "running"
		case u.active == "activating" && u.restarts > 0:
			s.State, s.Message = "starting", fmt.Sprintf("It ended by itself and starts again (%d so far)", u.restarts)
		case u.active == "active" || u.active == "activating" || u.active == "reloading":
			s.State = "starting"
		case u.active == "deactivating":
			s.State = "stopping"
		case u.active == "failed" && w.Wanted == Running:
			s.State, s.Message = "failed", failure(u.result)
		default:
			s.State = "stopped"
		}
		if slices.Index(severity, s.State) > slices.Index(severity, worst.State) {
			worst = s
		}
		if box.State == "running" {
			memory += u.memory
			if t := time.Unix(box.StartedAt, 0).UTC(); box.StartedAt > 0 && (started == nil || t.After(*started)) {
				started = &t
			}
		}
	}
	worst.MemoryBytes, worst.StartedAt = memory, started
	return worst
}

func failure(result string) string {
	switch result {
	case "oom-kill":
		return "It needed more memory than it may use"
	case "timeout":
		return "It was not ready in time"
	case "start-limit-hit":
		return "It ended by itself again and again; its log says why"
	}
	return "It ended with an error; its log says why"
}

// colors are the sequences that programs send to a terminal.
var colors = regexp.MustCompile("\x1b\\[[0-9;?]*[A-Za-z]")

func (p *podman) Logs(ctx context.Context, w Workload, container string) ([]string, error) {
	if !slices.ContainsFunc(w.Containers, func(c Container) bool { return c.Name == container }) {
		return nil, errors.New("no such container")
	}
	// From the journal and not from podman: it still has them after a crash.
	out, err := p.run(ctx, 15*time.Second, "journalctl", "--user", "--unit", containerUnit(w.ID, container), "--lines", "200", "--output", "cat", "--no-pager", "--quiet")
	if err != nil {
		return nil, err
	}
	return cleanLines(out), nil
}

func cleanLines(out string) []string {
	lines := []string{}
	for _, line := range strings.Split(out, "\n") {
		line = strings.Map(func(r rune) rune {
			if r != '\t' && !unicode.IsPrint(r) {
				return -1
			}
			return r
		}, colors.ReplaceAllString(line, ""))
		if len(line) > 2000 {
			line = strings.ToValidUTF8(line[:2000], "") + "…"
		}
		if line != "" {
			lines = append(lines, line)
		}
	}
	return lines
}

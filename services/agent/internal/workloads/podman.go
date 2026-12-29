package workloads

import (
	"archive/tar"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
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
	Runtime   string
	MemoryMB  int
	CPUs      int
	OwnImages bool // the owner allows images that Orbit does not ship
}

// State is what really runs. The names of the states are part of the protocol.
type State struct {
	State       string
	Message     string
	MemoryBytes int64
	StartedAt   *time.Time
	Usage       []Usage
	// Ended means that all programs are done and should not start again by themselves.
	Ended bool
}

// engine runs workloads. Podman with systemd is the only one until a device
// needs another.
type engine interface {
	Info(ctx context.Context) (Info, error)
	// Start makes the workload run as described. Nothing happens to one that
	// already does.
	Start(ctx context.Context, w Workload, progress func(state string)) error
	// Prepare downloads what Start needs and checks it, without touching what runs.
	Prepare(ctx context.Context, w Workload, progress func(state string)) error
	// Forget deletes images that no container uses any more.
	Forget(ctx context.Context, images []string)
	Stop(ctx context.Context, w Workload) error
	// Remove deletes the workload, and its data only with DeleteData.
	Remove(ctx context.Context, w Workload) error
	State(ctx context.Context, w Workload) (State, error)
	// Logs returns the newest lines, or those that came after a cursor.
	Logs(ctx context.Context, w Workload, container, after string) (Log, error)
	// Secrets stores values for a workload that Start then uses by name.
	Secrets(ctx context.Context, id string, values map[string]string) error
	// Size is how much space the data takes at most in a backup.
	Size(ctx context.Context, w Workload) (int64, error)
	// Export writes a volume as a tar archive and returns the folder's permissions.
	Export(ctx context.Context, w Workload, volume string, to io.Writer) (mode string, err error)
	// Import replaces a volume with what Export wrote.
	Import(ctx context.Context, w Workload, volume, mode string, from io.Reader) error
	// Erase deletes the data and secrets of a workload that is not there.
	Erase(ctx context.Context, id string) error
	// Reveal reads the stored secrets of a workload, to hand them to another device.
	Reveal(ctx context.Context, w Workload) (map[string]string, error)
}

// podman writes Quadlet files and lets the account's systemd run them, so that
// containers do not depend on this program and come back after a reboot.
type podman struct {
	dir      string // of the Quadlet files
	logins   string // the file with the registry logins
	memoryAt string // the limit of the whole account
	ownAt    string // exists when images of one's own are allowed
	run      func(ctx context.Context, timeout time.Duration, program string, args ...string) (string, error)
	feed     func(ctx context.Context, timeout time.Duration, stdin, program string, args ...string) (string, error)
	pipe     func(ctx context.Context, timeout time.Duration, stdin io.Reader, stdout io.Writer, program string, args ...string) error
	meter    meter
}

func newPodman(home string) *podman {
	return &podman{
		dir:      filepath.Join(home, ".config", "containers", "systemd"),
		logins:   filepath.Join(home, ".config", "containers", "auth.json"),
		memoryAt: fmt.Sprintf("/sys/fs/cgroup/user.slice/user-%d.slice/memory.max", os.Getuid()),
		ownAt:    ownPath,
		run:      sysexec.Output,
		feed:     sysexec.Feed,
		pipe:     sysexec.Pipe,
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
	_, err = os.Stat(p.ownAt)
	info.OwnImages = err == nil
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
			// systemd would go on running a container whose file is gone.
			if name, ok := strings.CutSuffix(filepath.Base(path), ".container"); ok {
				_, _ = p.systemctl(ctx, 6*time.Minute, "stop", name+".service")
			}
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

func (p *podman) Prepare(ctx context.Context, w Workload, progress func(string)) error {
	if err := w.Validate(); err != nil {
		return err
	}
	for _, name := range w.SecretNames() {
		if _, err := p.run(ctx, 30*time.Second, "podman", "secret", "exists", secretName(w.secretOwner(), name)); err != nil {
			return errors.New("the secret " + name + " is not on this device; install the workload again")
		}
	}
	// Downloading here and not in the unit: it can take long, and a wrong image
	// or a missing network gets a clear answer.
	for _, c := range w.Containers {
		if _, err := p.run(ctx, 30*time.Second, "podman", "image", "exists", c.Image); err == nil {
			continue
		}
		progress("downloading")
		pull := []string{"pull", "--quiet"}
		if _, err := os.Stat(p.logins); err == nil {
			pull = append(pull, "--authfile", p.logins)
		}
		if _, err := p.run(ctx, 45*time.Minute, "podman", append(pull, c.Image)...); err != nil {
			return errors.New("the image could not be downloaded: " + err.Error())
		}
	}
	for _, c := range w.Containers {
		if c.User == 0 && !c.Root {
			if err := p.notRoot(ctx, w, c); err != nil {
				return err
			}
		}
	}
	return nil
}

func (p *podman) Forget(ctx context.Context, images []string) {
	for _, image := range images {
		// Fails while a workload uses the image, which is just right.
		_, _ = p.run(ctx, 5*time.Minute, "podman", "image", "rm", image)
	}
}

func (p *podman) Start(ctx context.Context, w Workload, progress func(string)) error {
	files, err := Files(w)
	if err != nil {
		return err
	}
	if err := p.Prepare(ctx, w, progress); err != nil {
		return err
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

// notRoot makes sure that the user of an image is somebody other than root. A
// name can hide that, so the image's own list of users has the last word.
func (p *podman) notRoot(ctx context.Context, w Workload, c Container) error {
	user, err := p.run(ctx, 30*time.Second, "podman", "image", "inspect", "--format", "{{.Config.User}}", c.Image)
	if err != nil {
		return errors.New("the user of the image could not be read: " + err.Error())
	}
	refused := errors.New("the image of " + c.Name + " runs as root; choose a user for it, such as 1000, or allow root for it")
	if isRoot(user) {
		return refused
	}
	name, _, _ := strings.Cut(user, ":")
	if _, err := strconv.Atoi(name); err == nil {
		return nil
	}
	// Copied out of a container that never starts.
	box := baseName(w.ID) + "-check-" + c.Name
	if _, err := p.run(ctx, 5*time.Minute, "podman", "create", "--replace", "--name", box, "--network", "none", "--entrypoint", "none", c.Image); err != nil {
		return errors.New("the image could not be checked: " + err.Error())
	}
	defer func() {
		_, _ = p.run(context.WithoutCancel(ctx), time.Minute, "podman", "rm", "--force", "--ignore", box)
	}()
	list, err := p.run(ctx, time.Minute, "podman", "cp", box+":/etc/passwd", "-")
	if err != nil {
		return errors.New("the users of the image could not be read; choose a user for it, such as 1000")
	}
	if id, found := userID(list, name); !found || id == 0 {
		return refused
	}
	return nil
}

// isRoot reads the user of an image: a name or number, maybe with a group.
func isRoot(user string) bool {
	name, _, _ := strings.Cut(user, ":")
	id, err := strconv.Atoi(name)
	return name == "" || name == "root" || err == nil && id == 0
}

// userID looks a name up in a tar archive with a passwd file.
func userID(archive, name string) (int, bool) {
	r := tar.NewReader(strings.NewReader(archive))
	if _, err := r.Next(); err != nil {
		return 0, false
	}
	raw, _ := io.ReadAll(io.LimitReader(r, 1<<20))
	for line := range strings.Lines(string(raw)) {
		if f := strings.Split(line, ":"); len(f) > 2 && f[0] == name {
			id, err := strconv.Atoi(f[2])
			return id, err == nil
		}
	}
	return 0, false
}

// Secrets hands the values to Podman, on standard input. It keeps them in the
// account's home, which no other user can open.
func (p *podman) Secrets(ctx context.Context, id string, values map[string]string) error {
	if !ValidID(id) || len(values) > 100 {
		return errors.New("invalid request")
	}
	for name, value := range values {
		if !ValidSecret(name, value) {
			return errors.New("the secret " + name + " is not valid")
		}
	}
	for name, value := range values {
		if _, err := p.feed(ctx, 30*time.Second, value, "podman", "secret", "create", "--replace", "--label", labelKey+"="+id, secretName(id, name), "-"); err != nil {
			return errors.New("podman did not store the secret " + name)
		}
	}
	return nil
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
	if err := p.gone(ctx, "network", baseName(w.ID)); err != nil {
		return err
	}
	if w.DeleteData {
		if err := p.Erase(ctx, w.ID); err != nil {
			return err
		}
	}
	if w.TrialOf != "" {
		return nil // the images belong to the workload that it copied
	}
	for _, c := range w.Containers {
		p.Forget(ctx, []string{c.Image})
	}
	return nil
}

// gone deletes something of Podman's if it is there.
func (p *podman) gone(ctx context.Context, kind, name string) error {
	if _, err := p.run(ctx, 30*time.Second, "podman", kind, "exists", name); err != nil {
		return nil
	}
	if _, err := p.run(ctx, 5*time.Minute, "podman", kind, "rm", name); err != nil {
		return fmt.Errorf("the %s could not be deleted: %w", kind, err)
	}
	return nil
}

// Erase deletes the data and the secrets, which open nothing without it.
func (p *podman) Erase(ctx context.Context, id string) error {
	if !ValidID(id) {
		return errors.New("invalid id")
	}
	// By name and not from the list, which may have been longer once.
	for kind, prefix := range map[string]string{"volume": volumeName(id, ""), "secret": secretName(id, "")} {
		out, err := p.run(ctx, 30*time.Second, "podman", kind, "ls", "--format", "{{.Name}}")
		if err != nil {
			return fmt.Errorf("podman did not list its %ss: %w", kind, err)
		}
		for _, name := range strings.Fields(out) {
			if strings.HasPrefix(name, prefix) {
				if err := p.gone(ctx, kind, name); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// copyLimit is how long one volume may take, on a slow disk too.
const copyLimit = 6 * time.Hour

var folderMode = regexp.MustCompile(`^[0-7]{3,4}$`)

// folder is where a volume lies. Its files belong to the user ids of the
// containers, so only commands inside "podman unshare" can read them.
func (p *podman) folder(ctx context.Context, name string) (string, error) {
	dir, err := p.run(ctx, 30*time.Second, "podman", "volume", "inspect", "--format", "{{.Mountpoint}}", name)
	if err == nil && !path.IsAbs(dir) {
		err = errors.New("podman did not say where it is")
	}
	if err != nil {
		return "", fmt.Errorf("the data %s was not found: %w", name, err)
	}
	return dir, nil
}

func (p *podman) Size(ctx context.Context, w Workload) (sum int64, err error) {
	for _, v := range w.volumes() {
		dir, err := p.folder(ctx, volumeName(w.ID, v))
		if err != nil {
			return 0, err
		}
		out, err := p.run(ctx, 10*time.Minute, "podman", "unshare", "du", "-sk", dir)
		kb, parseErr := strconv.ParseInt(strings.SplitN(out, "\t", 2)[0], 10, 64)
		if err = errors.Join(err, parseErr); err != nil {
			return 0, fmt.Errorf("the size of the data could not be read: %w", err)
		}
		sum += kb << 10
	}
	return sum, nil
}

func (p *podman) Export(ctx context.Context, w Workload, volume string, to io.Writer) (string, error) {
	name := volumeName(w.ID, volume)
	dir, err := p.folder(ctx, name)
	if err != nil {
		return "", err
	}
	mode, err := p.run(ctx, 30*time.Second, "podman", "unshare", "stat", "--format", "%a", dir)
	if err == nil && !folderMode.MatchString(mode) {
		err = errors.New("unexpected permissions " + mode)
	}
	if err != nil {
		return "", fmt.Errorf("the data could not be read: %w", err)
	}
	return mode, p.pipe(ctx, copyLimit, nil, to, "podman", "volume", "export", name)
}

func (p *podman) Import(ctx context.Context, w Workload, volume, mode string, from io.Reader) error {
	if !folderMode.MatchString(mode) {
		return errors.New("the backup has no valid permissions")
	}
	name := volumeName(w.ID, volume)
	// Importing only adds files, so it starts with an empty volume.
	if _, err := p.run(ctx, 30*time.Second, "podman", "volume", "exists", name); err == nil {
		if _, err := p.run(ctx, 10*time.Minute, "podman", "volume", "rm", name); err != nil {
			return fmt.Errorf("the old data could not be replaced: %w", err)
		}
	}
	if _, err := p.run(ctx, time.Minute, "podman", "volume", "create", "--label", labelKey+"="+w.ID, name); err != nil {
		return err
	}
	if err := p.pipe(ctx, copyLimit, from, nil, "podman", "volume", "import", name, "-"); err != nil {
		return err
	}
	dir, err := p.folder(ctx, name)
	if err != nil {
		return err
	}
	_, err = p.run(ctx, time.Minute, "podman", "unshare", "chmod", mode, dir)
	return err
}

type podmanContainer struct {
	Names     []string `json:"Names"`
	State     string   `json:"State"`
	Status    string   `json:"Status"`
	StartedAt int64    `json:"StartedAt"`
	Pid       int      `json:"Pid"`
}

func (p *podman) containers(ctx context.Context, id string) ([]podmanContainer, error) {
	list := func() (string, error) {
		return p.run(ctx, time.Minute, "podman", "ps", "--all", "--filter", "label="+labelKey+"="+id, "--format", "json")
	}
	out, err := list()
	if err != nil && strings.Contains(err.Error(), "podman system migrate") {
		// When all processes of the account were killed at once, Podman waits for
		// one that is gone. It names this command, which starts it anew.
		if _, err := p.run(ctx, time.Minute, "podman", "system", "migrate"); err != nil {
			return nil, errors.New("podman could not recover: " + err.Error())
		}
		out, err = list()
	}
	if err != nil {
		return nil, errors.New("podman did not answer: " + err.Error())
	}
	var found []podmanContainer
	if out == "" {
		return nil, nil
	}
	if err := json.Unmarshal([]byte(out), &found); err != nil {
		return nil, errors.New("podman's answer was not readable")
	}
	return found, nil
}

func (p *podman) State(ctx context.Context, w Workload) (State, error) {
	list, err := p.containers(ctx, w.ID)
	if err != nil {
		return State{}, err
	}
	out, err := p.systemctl(ctx, 20*time.Second, append([]string{"show", "-p", "Id,ActiveState,SubState,Result,NRestarts,MemoryCurrent,TasksCurrent,CPUUsageNSec,ExecMainExitTimestampMonotonic"}, w.units()...)...)
	if err != nil {
		return State{}, errors.New("systemd did not answer: " + err.Error())
	}
	units := parseUnits(out)
	st := judge(w, list, units)
	st.Usage = p.meter.read(w, list, units, time.Now())
	return st, nil
}

type unitState struct {
	active, sub, result string
	restarts            int
	memory              int64
	tasks               int
	cpu                 int64 // nanoseconds since it started
	ended               bool  // its program ran and ended without an error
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
		tasks, _ := strconv.Atoi(v["TasksCurrent"])
		cpu, err := strconv.ParseInt(v["CPUUsageNSec"], 10, 64)
		if err != nil {
			cpu = -1
		}
		exited, _ := strconv.ParseInt(v["ExecMainExitTimestampMonotonic"], 10, 64)
		ended := exited > 0 && v["Result"] == "success" && (v["ActiveState"] == "inactive" || v["SubState"] == "exited")
		units[v["Id"]] = unitState{v["ActiveState"], v["SubState"], v["Result"], restarts, memory, tasks, cpu, ended}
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
	ended := 0
	for _, c := range w.Containers {
		u := units[containerUnit(w.ID, c.Name)]
		if u.ended && c.Restart != "" && w.Wanted == Running {
			ended++ // done, such as a step that prepares a database
			continue
		}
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
	if ended == len(w.Containers) {
		return State{State: "stopped", Message: "It ended by itself without an error and stays off, as chosen", Ended: true}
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

// events are lines that Podman itself writes for every step, with all labels of
// the image, and the bare id of a new container. Its errors look different.
var events = regexp.MustCompile(`^(\d{4}-\d\d-\d\d \d\d:\d\d:\d\d\.\d+ \+0000 UTC m=\+\S+ (container|image|volume|network|secret) .*|[0-9a-f]{64})$`)

// Log is a part of what a container wrote. Cursor is where the next part begins;
// it is empty while nothing was written.
type Log struct {
	Lines  []string `json:"lines"`
	Cursor string   `json:"cursor,omitempty"`
}

// cursorRE is how the journal names a place in itself.
var cursorRE = regexp.MustCompile(`^[a-z0-9]+=[a-z0-9]+(;[a-z0-9]+=[a-z0-9]+)*$`)

const cursorMark = "-- cursor: "

func (p *podman) Logs(ctx context.Context, w Workload, container, after string) (Log, error) {
	if !slices.ContainsFunc(w.Containers, func(c Container) bool { return c.Name == container }) {
		return Log{}, errors.New("no such container")
	}
	// From the journal and not from podman: it still has them after a crash.
	args := []string{"--user", "--unit", containerUnit(w.ID, container), "--lines", "400", "--output", "cat", "--no-pager", "--quiet", "--show-cursor"}
	if after != "" {
		if len(after) > 400 || !cursorRE.MatchString(after) {
			return Log{}, errors.New("the place in the log is not valid")
		}
		args = append(args, "--after-cursor="+after)
	}
	out, err := p.run(ctx, 15*time.Second, "journalctl", args...)
	if err != nil {
		return Log{}, err
	}
	log := Log{Cursor: after}
	if i := strings.LastIndex(out, cursorMark); i >= 0 && (i == 0 || out[i-1] == '\n') {
		if cursor := strings.TrimSpace(out[i+len(cursorMark):]); cursorRE.MatchString(cursor) {
			out, log.Cursor = out[:i], cursor
		}
	}
	log.Lines = cleanLines(out)
	return log, nil
}

// Reveal asks Podman for the values. Its answer has one line break at the end that
// does not belong to the value.
func (p *podman) Reveal(ctx context.Context, w Workload) (map[string]string, error) {
	out := map[string]string{}
	for _, name := range w.SecretNames() {
		var value strings.Builder
		if err := p.pipe(ctx, 30*time.Second, nil, &value, "podman", "secret", "inspect", "--showsecret", "--format", "{{.SecretData}}", secretName(w.secretOwner(), name)); err != nil {
			return nil, errors.New("the secret " + name + " could not be read") // without what podman says
		}
		text := strings.TrimSuffix(value.String(), "\n")
		if !ValidSecret(name, text) {
			return nil, errors.New("the secret " + name + " could not be read")
		}
		out[name] = text
	}
	return out, nil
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
		if line != "" && !events.MatchString(line) {
			lines = append(lines, line)
		}
	}
	return lines
}

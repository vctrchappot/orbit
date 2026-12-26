// Package workloads describes containers that Orbit runs for people.
//
// This file is the same in the control plane and in the agent, and a test keeps
// it that way: both check every specification with the same rules. What has no
// field here cannot be asked for, such as privileged mode, the host's network,
// added capabilities, host folders or raw options of the container runtime.
package workloads

import (
	"errors"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// What a person wants from a workload.
const (
	Running = "running"
	Stopped = "stopped"
	Removed = "removed"
)

// Workloads publish on loopback ports of this range only, so that a request to
// open one to the tailnet can never name another service of the device.
const (
	PortMin = 21000
	PortMax = 21999
)

// Workload is one application: containers that share a private network.
type Workload struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Revision int64  `json:"revision"`
	Wanted   string `json:"wanted"`
	// DeleteData only counts together with Removed.
	DeleteData bool `json:"delete_data,omitempty"`
	// Edited is the revision of the last change of the settings. It makes the
	// containers start again, also when only the value of a secret changed.
	Edited int64 `json:"edited,omitempty"`
	// BackupHour is when the device copies the data every day, in its own time.
	// Without one it only does so when asked.
	BackupHour *int        `json:"backup_hour,omitempty"`
	Containers []Container `json:"containers"`
	// TrialOf makes this a copy that tries out a backup of the named workload: it
	// uses that one's secrets, has no way out and does not come back after a
	// restart. Nobody can ask for it; only the agent makes one.
	TrialOf string `json:"-"`
}

type Container struct {
	Name string `json:"name"`
	// Image is pinned by its digest, so it cannot change by itself.
	Image string            `json:"image"`
	Args  []string          `json:"args,omitempty"`
	Env   map[string]string `json:"env,omitempty"`
	// Secrets are settings whose values are never part of a specification.
	Secrets []SecretRef `json:"secrets,omitempty"`
	// User is the user id inside the container. 0 means the one that the image
	// names; the agent refuses to start an image that names root or nobody.
	User int `json:"user"`
	// Root runs the program as root inside its container, with RootCapabilities.
	// Outside it is the account of the workloads, never root of the device.
	Root bool `json:"root,omitempty"`
	// Writable lets the program change its own files until the container ends.
	// Only volumes are kept.
	Writable bool `json:"writable,omitempty"`

	MemoryMB    int      `json:"memory_mb"`
	CPUs        float64  `json:"cpus"`
	PIDs        int      `json:"pids"`
	Health      Health   `json:"health"`
	Volumes     []Volume `json:"volumes,omitempty"`
	Ports       []Port   `json:"ports,omitempty"`
	StopSeconds int      `json:"stop_seconds"`
}

// Health is a command inside the container that ends with 0 when all is well.
// Without a command, a container counts as running as soon as its program does.
type Health struct {
	Command         []string `json:"command,omitempty"`
	IntervalSeconds int      `json:"interval_seconds,omitempty"`
	StartSeconds    int      `json:"start_seconds,omitempty"`
}

// SecretRef puts a stored secret into a setting. Containers of a workload may
// share one, such as an application and its database.
type SecretRef struct {
	Env  string `json:"env"`
	Name string `json:"name"`
}

// ImageInfo is what a registry says about an image, for the device's processor.
type ImageInfo struct {
	// Image is the full name with the digest that belongs to the tag right now.
	Image string `json:"image"`
	// User is what the image names; Root says that this is root or nobody.
	User    string   `json:"user"`
	Root    bool     `json:"root"`
	Ports   []int    `json:"ports"`
	Volumes []string `json:"volumes"`
	Health  []string `json:"health,omitempty"`
	// DownloadMB is the compressed size.
	DownloadMB int    `json:"download_mb"`
	Error      string `json:"error,omitempty"`
}

// RootCapabilities are all that root has inside a container: enough to hand
// folders to other users and to continue as one of them, as many images do. The
// list is fixed on purpose. Containers without Root have none.
var RootCapabilities = []string{"CHOWN", "DAC_OVERRIDE", "FOWNER", "KILL", "SETGID", "SETUID"}

// Shipped is how a built-in template uses an image.
type Shipped struct {
	Health []string
	// Env are the settings that a template or its options set.
	Env []string
}

// ShippedImages are the images of the built-in templates. All others need the
// owner's permission on the device, and so does another use of these: many images
// download and start any program when a setting tells them to.
var ShippedImages = map[string]Shipped{
	"docker.io/itzg/minecraft-server": {
		Health: []string{"mc-health"},
		Env: []string{"EULA", "TYPE", "VIEW_DISTANCE", "SIMULATION_DISTANCE", "ENABLE_WHITELIST", "ENFORCE_WHITELIST",
			"WHITELIST", "OPS", "MAX_PLAYERS", "MEMORY"},
	},
}

// Own reports whether the workload needs the owner's permission on the device:
// it is not what a built-in template makes.
func (w Workload) Own() bool {
	return slices.ContainsFunc(w.Containers, func(c Container) bool { return !c.shipped() })
}

func (c Container) shipped() bool {
	name, _, _ := strings.Cut(c.Image, "@")
	known, ok := ShippedImages[name]
	if !ok || c.Root || len(c.Args) > 0 || len(c.Secrets) > 0 || !slices.Equal(c.Health.Command, known.Health) {
		return false
	}
	for k, v := range c.Env {
		// Simple values only, so that none becomes an option or an address.
		if !slices.Contains(known.Env, k) || !simpleRE.MatchString(v) {
			return false
		}
	}
	return true
}

// Volume is storage that belongs to the workload and outlives its containers.
type Volume struct {
	Name string `json:"name"`
	Path string `json:"path"`
}

// Port publishes a TCP port of the container on the device's loopback address.
type Port struct {
	Container int `json:"container"`
	Host      int `json:"host"`
}

var (
	idRE   = regexp.MustCompile(`^wl_[a-z0-9]{8,40}$`)
	nameRE = regexp.MustCompile(`^[a-z0-9]{1,20}$`)
	// hostRE is for containers, which reach each other under their names.
	hostRE = regexp.MustCompile(`^[a-z0-9]([a-z0-9_-]{0,38}[a-z0-9])?$`)
	// imageRE matches a full name with a digest. There is no way to name a file,
	// this device or the runtime's own store.
	imageRE  = regexp.MustCompile(`^[a-z0-9][a-z0-9.-]*\.[a-z]{2,}(:[0-9]{1,5})?(/[a-z0-9]+([._-]+[a-z0-9]+)*)+@sha256:[0-9a-f]{64}$`)
	envRE    = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,63}$`)
	wordRE   = regexp.MustCompile(`^[A-Za-z0-9_./:=@,+-]{1,200}$`)
	simpleRE = regexp.MustCompile(`^[A-Za-z0-9_,]*$`)
	folderRE = regexp.MustCompile(`^(/[A-Za-z0-9_][A-Za-z0-9._-]*)+$`)
)

// Report is what the workload agent says about its account, after every change
// and at least twice a minute.
type Report struct {
	AgentVersion string `json:"agent_version"`
	Runtime      string `json:"runtime"`
	// MemoryMB and CPUs are what all workloads together may use at most.
	MemoryMB int `json:"memory_mb"`
	CPUs     int `json:"cpus"`
	// OwnImages means the owner allowed images that Orbit does not ship.
	OwnImages bool `json:"own_images"`
	// Problem says why nothing can run.
	Problem   string  `json:"problem,omitempty"`
	Workloads []Entry `json:"workloads"`
}

// Entry is what really runs of one workload.
type Entry struct {
	ID string `json:"id"`
	// Revision is the wish that this answers.
	Revision    int64      `json:"revision"`
	State       string     `json:"state"`
	Message     string     `json:"message,omitempty"`
	MemoryBytes int64      `json:"memory_bytes,omitempty"`
	StartedAt   *time.Time `json:"started_at,omitempty"`
	// LastBackup is the newest copy of the data. BackupProblem says why the last
	// attempt to make, restore or test one failed.
	LastBackup    *time.Time `json:"last_backup,omitempty"`
	BackupProblem string     `json:"backup_problem,omitempty"`
	// Testing is the id of the backup that is being tried out right now.
	Testing string `json:"testing,omitempty"`
	// Checking means that a copy was made and is being read back, or that a backup
	// is being read before it replaces the data. The application runs meanwhile.
	Checking bool `json:"checking,omitempty"`
}

// Why a backup was made.
const (
	BackupDaily  = "daily"
	BackupManual = "manual"
	// BackupBefore keeps what a restore replaces.
	BackupBefore = "before_restore"
)

// Backup is a copy of all volumes of a workload, made while it was stopped.
type Backup struct {
	ID        string    `json:"id"`
	CreatedAt time.Time `json:"created_at"`
	Kind      string    `json:"kind"`
	Bytes     int64     `json:"bytes"`
	// Images are what ran then, by container. Older data in a newer version works
	// more often than the other way around.
	Images  map[string]string `json:"images"`
	Volumes []BackupVolume    `json:"volumes"`
	// TestedAt is when a copy last started from it; TestProblem why it did not.
	TestedAt    *time.Time `json:"tested_at,omitempty"`
	TestProblem string     `json:"test_problem,omitempty"`
}

type BackupVolume struct {
	Name   string `json:"name"`
	Bytes  int64  `json:"bytes"`
	SHA256 string `json:"sha256"`
	// Mode are the permissions of the folder itself, which the archive lacks.
	Mode string `json:"mode"`
}

var backupRE = regexp.MustCompile(`^[0-9]{8}-[0-9]{6}$`)

// ValidBackupID reports whether id can name a backup and its folder.
func ValidBackupID(id string) bool { return backupRE.MatchString(id) }

// HasData reports whether there is anything to back up.
func (w Workload) HasData() bool {
	return slices.ContainsFunc(w.Containers, func(c Container) bool { return len(c.Volumes) > 0 })
}

// States are the values of Entry.State. "running" means running and healthy.
var States = []string{"downloading", "starting", "backing_up", "restoring", Running, "unhealthy", "stopping", Stopped, "failed", Removed}

// Access is a way in: Port is the one people use, Host the loopback port behind it.
type Access struct {
	Name string `json:"name"`
	Port int    `json:"port"`
	Host int    `json:"host"`
	// Web is for browsers: Tailscale adds HTTPS with a real certificate.
	Web bool `json:"web,omitempty"`
}

// OpenPorts is the management agent's answer to the list of ways in.
type OpenPorts struct {
	// Host is the device's name on the tailnet.
	Host  string       `json:"host"`
	Ports []PortResult `json:"ports"`
	Error string       `json:"error,omitempty"`
}

type PortResult struct {
	Port  int    `json:"port"`
	Error string `json:"error,omitempty"`
}

// ValidID reports whether id can name a workload, its units and its volumes.
func ValidID(id string) bool { return idRE.MatchString(id) }

// plain accepts text that means itself everywhere: systemd, its unit files, the
// container runtime and a shell all leave it alone.
func plain(s string, limit int) bool {
	return len(s) <= limit && utf8.ValidString(s) && !strings.ContainsAny(s, "%$\"'\\`") &&
		strings.IndexFunc(s, func(r rune) bool { return !unicode.IsPrint(r) }) < 0
}

func between(n, low, high int) bool { return n >= low && n <= high }

// SecretNames lists the secrets that the workload needs.
func (w Workload) SecretNames() (names []string) {
	for _, c := range w.Containers {
		for _, s := range c.Secrets {
			if !slices.Contains(names, s.Name) {
				names = append(names, s.Name)
			}
		}
	}
	return names
}

// ValidSecret checks a value before it is stored. Unlike a setting it may have
// any character, because it never becomes part of a file or a command.
func ValidSecret(name, value string) bool {
	return nameRE.MatchString(name) && between(len(value), 1, 8192) && !strings.ContainsRune(value, 0)
}

// MemoryMB is what all containers together may use.
func (w Workload) MemoryMB() (sum int) {
	for _, c := range w.Containers {
		sum += c.MemoryMB
	}
	return sum
}

// Validate refuses everything that is not explicitly allowed.
func (w Workload) Validate() error {
	switch {
	case !ValidID(w.ID):
		return errors.New("the workload has no valid id")
	case strings.TrimSpace(w.Name) == "" || !plain(w.Name, 60):
		return errors.New("the name must have 1 to 60 characters, without quotes, %, $ or \\")
	case w.Revision < 1:
		return errors.New("the revision is missing")
	case w.Wanted != Running && w.Wanted != Stopped && w.Wanted != Removed:
		return errors.New("the wanted state is unknown")
	case w.BackupHour != nil && !between(*w.BackupHour, 0, 23):
		return errors.New("the hour of the backup must be 0 to 23")
	case !between(len(w.Containers), 1, 8):
		return errors.New("a workload has 1 to 8 containers")
	}
	names, ports := map[string]bool{}, map[int]bool{}
	for _, c := range w.Containers {
		if err := c.validate(); err != nil {
			return fmt.Errorf("container %q: %w", c.Name, err)
		}
		if names[c.Name] {
			return fmt.Errorf("container %q exists twice", c.Name)
		}
		names[c.Name] = true
		for _, p := range c.Ports {
			if ports[p.Host] {
				return fmt.Errorf("port %d is used twice", p.Host)
			}
			ports[p.Host] = true
		}
	}
	return nil
}

func (c Container) validate() error {
	switch {
	case !hostRE.MatchString(c.Name):
		return errors.New("the name may only have small letters and digits")
	case !imageRE.MatchString(c.Image):
		return errors.New("the image needs a registry and a sha256 digest")
	case !between(c.User, 0, 65535):
		return errors.New("the user is not valid")
	case c.Root && c.User != 0:
		return errors.New("it runs either as root or as another user")
	case !between(c.MemoryMB, 32, 1<<20):
		return errors.New("a memory limit is required")
	case !(c.CPUs >= 0.1 && c.CPUs <= 256):
		return errors.New("a CPU limit is required")
	case !between(c.PIDs, 16, 32768):
		return errors.New("a process limit is required")
	case !between(c.StopSeconds, 1, 300):
		return errors.New("the time to stop must be 1 to 300 seconds")
	case len(c.Health.Command) > 20:
		return errors.New("the health check is too long")
	case len(c.Health.Command) > 0 && (!between(c.Health.IntervalSeconds, 5, 3600) || !between(c.Health.StartSeconds, 0, 3600)):
		return errors.New("the times of the health check are out of range")
	case len(c.Args) > 50 || len(c.Env)+len(c.Secrets) > 100 || len(c.Volumes) > 10 || len(c.Ports) > 20:
		return errors.New("too many settings")
	}
	for _, arg := range c.Args {
		// On its own, a semicolon would end the command line for systemd and the
		// rest would run outside the container.
		if arg == "" || !plain(arg, 1000) || strings.Contains(arg, ";") {
			return fmt.Errorf("the argument %q has characters that are not allowed", arg)
		}
	}
	for _, word := range c.Health.Command {
		if !wordRE.MatchString(word) {
			return fmt.Errorf("the health check has characters that are not allowed: %q", word)
		}
	}
	for k, v := range c.Env {
		if !envRE.MatchString(k) || !plain(v, 2000) {
			return fmt.Errorf("the setting %q has characters that are not allowed; a secret may have any", k)
		}
	}
	names := map[string]bool{}
	for _, s := range c.Secrets {
		_, double := c.Env[s.Env]
		if !envRE.MatchString(s.Env) || !nameRE.MatchString(s.Name) || double || names[s.Env] {
			return fmt.Errorf("the secret %q is not valid or its setting exists twice", s.Env)
		}
		names[s.Env] = true
	}
	seen := map[string]bool{}
	for _, v := range c.Volumes {
		if !nameRE.MatchString(v.Name) || !folderRE.MatchString(v.Path) || len(v.Path) > 200 || path.Clean(v.Path) != v.Path {
			return fmt.Errorf("the volume %q is not allowed", v.Name)
		}
		for _, system := range []string{"/proc", "/sys", "/dev", "/run", "/etc"} {
			// Many programs keep their settings in a folder of /etc, which is fine.
			if v.Path == system || system != "/etc" && strings.HasPrefix(v.Path, system+"/") {
				return fmt.Errorf("the volume %q must not cover %s", v.Name, system)
			}
		}
		if seen[v.Path] {
			return fmt.Errorf("%s is used twice", v.Path)
		}
		seen[v.Path] = true
	}
	for _, p := range c.Ports {
		if !between(p.Container, 1, 65535) || !between(p.Host, PortMin, PortMax) {
			return fmt.Errorf("port %d is not allowed", p.Host)
		}
	}
	return nil
}

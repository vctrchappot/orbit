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
	DeleteData bool        `json:"delete_data,omitempty"`
	Containers []Container `json:"containers"`
}

type Container struct {
	Name string `json:"name"`
	// Image is pinned by its digest, so it cannot change by itself.
	Image string            `json:"image"`
	Args  []string          `json:"args,omitempty"`
	Env   map[string]string `json:"env,omitempty"`
	// User is the user id inside the container and never root.
	User        int      `json:"user"`
	MemoryMB    int      `json:"memory_mb"`
	CPUs        float64  `json:"cpus"`
	PIDs        int      `json:"pids"`
	Health      Health   `json:"health"`
	Volumes     []Volume `json:"volumes,omitempty"`
	Ports       []Port   `json:"ports,omitempty"`
	StopSeconds int      `json:"stop_seconds"`
}

// Health is a command inside the container that ends with 0 when all is well.
type Health struct {
	Command         []string `json:"command"`
	IntervalSeconds int      `json:"interval_seconds"`
	StartSeconds    int      `json:"start_seconds"`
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
	idRE     = regexp.MustCompile(`^wl_[a-z0-9]{8,40}$`)
	nameRE   = regexp.MustCompile(`^[a-z0-9]{1,20}$`)
	imageRE  = regexp.MustCompile(`^[a-z0-9][a-z0-9.-]*\.[a-z]{2,}(:[0-9]{1,5})?(/[a-z0-9]+([._-]+[a-z0-9]+)*)+@sha256:[0-9a-f]{64}$`)
	envRE    = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,63}$`)
	wordRE   = regexp.MustCompile(`^[A-Za-z0-9_./:=@,+-]{1,200}$`)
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
}

// States are the values of Entry.State. "running" means running and healthy.
var States = []string{"downloading", "starting", Running, "unhealthy", "stopping", Stopped, "failed", Removed}

// Access is a way in: Port is the one people use, Host the loopback port behind it.
type Access struct {
	Name string `json:"name"`
	Port int    `json:"port"`
	Host int    `json:"host"`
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
	case !nameRE.MatchString(c.Name):
		return errors.New("the name may only have small letters and digits")
	case !imageRE.MatchString(c.Image):
		return errors.New("the image needs a registry and a sha256 digest")
	case !between(c.User, 1, 65535):
		return errors.New("it must run as a user other than root")
	case !between(c.MemoryMB, 32, 1<<20):
		return errors.New("a memory limit is required")
	case !(c.CPUs >= 0.1 && c.CPUs <= 256):
		return errors.New("a CPU limit is required")
	case !between(c.PIDs, 16, 32768):
		return errors.New("a process limit is required")
	case !between(c.StopSeconds, 1, 300):
		return errors.New("the time to stop must be 1 to 300 seconds")
	case !between(len(c.Health.Command), 1, 20):
		return errors.New("a health check is required")
	case !between(c.Health.IntervalSeconds, 5, 3600) || !between(c.Health.StartSeconds, 0, 3600):
		return errors.New("the times of the health check are out of range")
	case len(c.Args) > 50 || len(c.Env) > 100 || len(c.Volumes) > 10 || len(c.Ports) > 20:
		return errors.New("too many settings")
	}
	for _, word := range append(append([]string{}, c.Args...), c.Health.Command...) {
		if !wordRE.MatchString(word) {
			return fmt.Errorf("the argument %q has characters that are not allowed", word)
		}
	}
	for k, v := range c.Env {
		if !envRE.MatchString(k) || !plain(v, 2000) {
			return fmt.Errorf("the setting %q is not allowed", k)
		}
	}
	seen := map[string]bool{}
	for _, v := range c.Volumes {
		if !nameRE.MatchString(v.Name) || !folderRE.MatchString(v.Path) || len(v.Path) > 200 || path.Clean(v.Path) != v.Path {
			return fmt.Errorf("the volume %q is not allowed", v.Name)
		}
		for _, system := range []string{"/proc", "/sys", "/dev", "/run", "/etc"} {
			if v.Path == system || strings.HasPrefix(v.Path, system+"/") {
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

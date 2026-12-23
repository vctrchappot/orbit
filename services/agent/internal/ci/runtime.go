package ci

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/vctr/compute-hub/services/agent/internal/sysexec"
)

// engine is a container runtime that can enforce limits.
type engine struct {
	path     string
	name     string // "podman" or "docker"
	rootless bool
	cpus     int
	memoryMB int
}

// lookRuntime finds podman or docker, preferring podman because it runs without
// a root daemon.
func lookRuntime() (string, string) {
	for _, name := range []string{"podman", "docker"} {
		if p, ok := sysexec.FindExe(name); ok {
			return p, name
		}
	}
	return "", ""
}

func detect(ctx context.Context) (engine, error) {
	path, name := lookRuntime()
	if path == "" {
		return engine{}, errors.New("no container runtime found (install podman or docker)")
	}
	// Rootless podman needs the setuid helpers newuidmap and newgidmap, which a
	// service with NoNewPrivileges cannot use.
	if name == "podman" && os.Getuid() > 0 && noNewPrivileges("/proc/self/status") {
		return engine{name: name}, errors.New("rootless podman cannot start from this service: set NoNewPrivileges=no for the agent (see docs/ci.md)")
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	args := []string{"info", "--format", "{{json .}}"}
	if name == "podman" {
		args = []string{"info", "--format", "json"}
	}
	out, err := sysexec.Command(ctx, path, args...).Output()
	if err != nil {
		return engine{}, errors.New(name + " is installed but not usable (is it running?)")
	}
	e, err := parseInfo(name, out)
	e.path = path
	return e, err
}

// parseInfo reads "info" output. A runtime that cannot limit CPU and memory is
// refused: a job must never be able to take the whole machine.
func parseInfo(name string, out []byte) (engine, error) {
	e := engine{name: name}
	if name == "podman" {
		var v struct {
			Host struct {
				CPUs        int      `json:"cpus"`
				MemTotal    int64    `json:"memTotal"`
				Controllers []string `json:"cgroupControllers"`
				OS          string   `json:"os"`
				Security    struct {
					Rootless bool `json:"rootless"`
				} `json:"security"`
			} `json:"host"`
		}
		if err := json.Unmarshal(out, &v); err != nil {
			return e, errors.New("podman info was not readable")
		}
		e.cpus, e.memoryMB, e.rootless = v.Host.CPUs, int(v.Host.MemTotal>>20), v.Host.Security.Rootless
		if !slices.Contains(v.Host.Controllers, "cpu") || !slices.Contains(v.Host.Controllers, "memory") {
			return e, errors.New("podman cannot limit CPU and memory here (cgroup v2 delegation of cpu and memory is missing)")
		}
		return e, nil
	}
	var v struct {
		NCPU            int
		MemTotal        int64
		OSType          string
		MemoryLimit     bool
		CpuCfsQuota     bool
		SecurityOptions []string
		ServerErrors    []string
	}
	if err := json.Unmarshal(out, &v); err != nil || len(v.ServerErrors) > 0 || v.NCPU == 0 {
		return e, errors.New("docker is installed but not usable (is it running?)")
	}
	e.cpus, e.memoryMB = v.NCPU, int(v.MemTotal>>20)
	e.rootless = slices.ContainsFunc(v.SecurityOptions, func(o string) bool { return strings.Contains(o, "rootless") })
	if v.OSType != "linux" {
		return e, errors.New("docker must run Linux containers")
	}
	if !v.MemoryLimit || !v.CpuCfsQuota {
		return e, errors.New("docker cannot limit CPU and memory here")
	}
	return e, nil
}

func noNewPrivileges(statusFile string) bool {
	b, err := os.ReadFile(statusFile) // absent outside Linux
	return err == nil && slices.ContainsFunc(strings.Split(string(b), "\n"), func(l string) bool {
		return strings.Join(strings.Fields(l), " ") == "NoNewPrivs: 1"
	})
}

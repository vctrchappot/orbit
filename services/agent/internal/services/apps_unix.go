//go:build !windows

package services

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/vctr/compute-hub/services/agent/internal/sysexec"
)

func samePath(a, b string) bool { return a == b }

func isSelf(pid int) bool { return pid == os.Getpid() || pid == os.Getppid() || pid <= 1 }

// Processes lists running programs.
func Processes(ctx context.Context) ([]Process, error) {
	out, err := sysexec.Output(ctx, 10*time.Second, "ps", "-axww", "-o", "pid=,uid=,rss=,pcpu=,args=")
	if err != nil {
		return nil, err
	}
	list := parsePS(out, os.Getuid())
	for i := range list {
		p := &list[i]
		if runtime.GOOS == "linux" {
			p.path, _ = os.Readlink("/proc/" + strconv.Itoa(p.PID) + "/exe")
			if b, err := os.ReadFile("/proc/" + strconv.Itoa(p.PID) + "/cmdline"); err == nil && len(b) > 0 {
				p.args = strings.Split(strings.TrimRight(string(b), "\x00"), "\x00")
			}
		}
		if p.path != "" {
			p.Name = filepath.Base(p.path)
		}
	}
	if runtime.GOOS == "darwin" {
		// comm is the full executable path on macOS, spaces included.
		if comm, err := sysexec.Output(ctx, 10*time.Second, "ps", "-axww", "-o", "pid=,comm="); err == nil {
			paths := parsePIDText(comm)
			for i := range list {
				if path := paths[list[i].PID]; path != "" {
					list[i].path, list[i].Name = path, filepath.Base(path)
				}
			}
		}
	}
	return list, nil
}

// fillArgs has nothing to do here: Processes already reads command lines.
func fillArgs(context.Context, []Process, []App) {}

func terminate(_ context.Context, pid int) error { return syscall.Kill(pid, syscall.SIGTERM) }

// launch starts a program that keeps running when the agent restarts.
func launch(ctx context.Context, a App) error {
	if strings.HasSuffix(a.Path, ".app") {
		args := []string{"-g", "-a", a.Path}
		if len(a.Args) > 0 {
			args = append(append(args, "--args"), a.Args...)
		}
		_, err := sysexec.Output(ctx, 30*time.Second, "open", args...)
		return err
	}
	// A plain child would die with the agent's systemd unit.
	if runtime.GOOS == "linux" {
		if run, ok := sysexec.FindExe("systemd-run"); ok {
			args := append([]string{"--user", "--collect", "--quiet", "--unit=orbit-app-" + a.ID, "--", a.Path}, a.Args...)
			if _, err := sysexec.Output(ctx, 30*time.Second, run, args...); err == nil {
				return nil
			}
		}
	}
	cmd := exec.Command(a.Path, a.Args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	cmd.Dir, _ = os.UserHomeDir()
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }()
	return nil
}

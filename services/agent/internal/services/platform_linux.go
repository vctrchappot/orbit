//go:build linux

package services

import (
	"context"
	"errors"
	"time"

	"github.com/vctr/compute-hub/services/agent/internal/sysexec"
)

const sshStoppedHint = "sshd is not listening on port 22"

func ollamaInstalled() bool {
	_, ok := sysexec.FindExe("ollama")
	return ok
}

// ollamaManager only manages a systemd *user* unit. The upstream installer
// creates a system unit, which needs root to control, so that case is read-only.
func ollamaManager(ctx context.Context) (string, string) {
	if _, err := sysexec.Output(ctx, 3*time.Second, "systemctl", "--user", "cat", "ollama.service"); err == nil {
		return "systemd-user", "Managed with systemctl --user"
	}
	if _, err := sysexec.Output(ctx, 3*time.Second, "systemctl", "cat", "ollama.service"); err == nil {
		return "", "Ollama runs as a system service; starting or stopping it needs root, which the agent never uses. Model unloading still works."
	}
	return "", ""
}

func ollamaControl(ctx context.Context, mgr, op string) error {
	if mgr != "systemd-user" {
		return errors.New("unsupported manager")
	}
	_, err := sysexec.Output(ctx, 60*time.Second, "systemctl", "--user", op, "ollama.service")
	return err
}

func sshInstalled() bool { return fileExists("/usr/sbin/sshd") || fileExists("/usr/bin/sshd") }

func sunshineInstalled() bool {
	_, ok := sysexec.FindExe("sunshine")
	return ok
}

func ollamaManagedRunning(ctx context.Context, mgr string) (bool, bool) {
	if mgr != "systemd-user" {
		return false, false
	}
	out, _ := sysexec.Output(ctx, 3*time.Second, "systemctl", "--user", "is-active", "ollama.service")
	return out == "active", out != ""
}

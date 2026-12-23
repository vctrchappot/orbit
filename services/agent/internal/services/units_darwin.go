//go:build darwin

package services

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/vctr/compute-hub/services/agent/internal/sysexec"
)

func launchTarget(label string) string { return "gui/" + strconv.Itoa(os.Getuid()) + "/" + label }

func agentPlist(label string) string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, "Library", "LaunchAgents", label+".plist")
}

// unitState treats the unit as a per-user launchd job.
func unitState(ctx context.Context, label string) string {
	out, err := sysexec.Output(ctx, 8*time.Second, "launchctl", "print", launchTarget(label))
	switch {
	case err == nil && strings.Contains(out, "state = running"):
		return StatusRunning
	case err == nil, fileExists(agentPlist(label)):
		return StatusStopped
	}
	return StatusNotInstalled
}

func unitControl(ctx context.Context, label, op string) error {
	run := func(args ...string) error {
		_, err := sysexec.Output(ctx, 30*time.Second, "launchctl", args...)
		return err
	}
	if op == CtlStop {
		return run("bootout", launchTarget(label))
	}
	// Loading fails harmlessly when the job is already loaded.
	if fileExists(agentPlist(label)) {
		_ = run("bootstrap", "gui/"+strconv.Itoa(os.Getuid()), agentPlist(label))
	}
	return run("kickstart", launchTarget(label))
}

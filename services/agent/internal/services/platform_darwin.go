//go:build darwin

package services

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/vctr/compute-hub/services/agent/internal/sysexec"
)

const sshStoppedHint = "Remote Login is off (System Settings › General › Sharing)"

func ollamaAppPath() string {
	home, _ := os.UserHomeDir()
	for _, p := range []string{"/Applications/Ollama.app", filepath.Join(home, "Applications", "Ollama.app")} {
		if dirExists(p) {
			return p
		}
	}
	return ""
}

func ollamaInstalled() bool {
	if ollamaAppPath() != "" {
		return true
	}
	_, ok := sysexec.FindExe("ollama")
	return ok
}

// ollamaManager picks how Ollama is managed for this user: the menu-bar app,
// or a Homebrew formula managed by `brew services` (a per-user LaunchAgent).
func ollamaManager(context.Context) (string, string) {
	if app := ollamaAppPath(); app != "" {
		return "app", "Managed through " + filepath.Base(app)
	}
	exe, ok := sysexec.FindExe("ollama")
	if !ok {
		return "", ""
	}
	real, err := filepath.EvalSymlinks(exe)
	if err == nil && strings.Contains(real, "/Cellar/ollama/") {
		if _, ok := sysexec.FindExe("brew"); ok {
			return "brew", "Managed with `brew services` (per-user LaunchAgent)"
		}
	}
	return "", "Ollama was found but not as the app or a Homebrew service; only model unloading is available."
}

func ollamaControl(ctx context.Context, mgr, op string) error {
	switch mgr {
	case "app":
		switch op {
		case CtlStart:
			_, err := sysexec.Output(ctx, 20*time.Second, "open", "-a", "Ollama")
			return err
		case CtlStop:
			_, err := sysexec.Output(ctx, 20*time.Second, "osascript", "-e", `tell application "Ollama" to quit`)
			return err
		case CtlRestart:
			if err := ollamaControl(ctx, mgr, CtlStop); err != nil {
				return err
			}
			time.Sleep(2 * time.Second)
			return ollamaControl(ctx, mgr, CtlStart)
		}
	case "brew":
		brew, ok := sysexec.FindExe("brew")
		if !ok {
			return errors.New("brew not found")
		}
		_, err := sysexec.Output(ctx, 60*time.Second, brew, "services", op, "ollama")
		return err
	}
	return errors.New("unsupported manager")
}

func sshInstalled() bool { return fileExists("/usr/sbin/sshd") }

func sunshineInstalled() bool {
	if dirExists("/Applications/Sunshine.app") {
		return true
	}
	_, ok := sysexec.FindExe("sunshine")
	return ok
}

func ollamaManagedRunning(ctx context.Context, mgr string) (bool, bool) {
	switch mgr {
	case "app":
		// The menu-bar app's process is named "Ollama"; `ollama serve` is lowercase.
		err := sysexec.Command(ctx, "pgrep", "-x", "Ollama").Run()
		return err == nil, true
	case "brew":
		brew, ok := sysexec.FindExe("brew")
		if !ok {
			return false, false
		}
		out, err := sysexec.Output(ctx, 10*time.Second, brew, "services", "info", "ollama", "--json")
		if err != nil {
			return false, false
		}
		return ParseBrewServiceRunning(out)
	}
	return false, false
}

//go:build darwin

package actions

import (
	"context"
	"os/exec"
	"time"
)

func platformSupportsLock() bool     { return true }
func platformPowerActions() []string { return []string{"sleep", "restart", "shutdown"} }

func executePlatform(ctx context.Context, actionType string, onBeforeSleep func()) (status, msg string) {
	c, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	switch actionType {
	case "lock_screen":
		if err := exec.CommandContext(c, "pmset", "displaysleepnow").Run(); err != nil {
			return "failed", "Failed to sleep/lock display: " + err.Error()
		}
		return "succeeded", "Display put to sleep (locks session per macOS settings)"

	case "sleep":
		if onBeforeSleep != nil {
			onBeforeSleep()
		}
		if err := exec.CommandContext(c, "pmset", "sleepnow").Run(); err != nil {
			return "failed", "Failed to sleep Mac: " + err.Error()
		}
		return "succeeded", "Sleep command accepted by macOS"

	case "restart":
		if err := exec.CommandContext(c, "osascript", "-e", `tell application "System Events" to restart`).Run(); err != nil {
			return "failed", "Failed to request restart: " + err.Error()
		}
		return "succeeded", "Restart requested (FileVault unlock may be required after reboot)"

	case "shutdown":
		if err := exec.CommandContext(c, "osascript", "-e", `tell application "System Events" to shut down`).Run(); err != nil {
			return "failed", "Failed to request shutdown: " + err.Error()
		}
		return "succeeded", "Shutdown requested"
	}
	return "unsupported", "Action is not in the agent allowlist"
}

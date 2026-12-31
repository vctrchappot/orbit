//go:build darwin

package actions

import (
	"context"
	"os/exec"
	"time"
)

func platformSupportsLock() bool       { return true }
func platformSupportsScreenWake() bool { return true }

// macOS opens a locked session only for its own password.
func platformSupportsUnlock() bool { return false }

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

	case "wake_screen":
		return wakeScreen(c)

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

// screenHold keeps the display on long enough to open the screen view. macOS
// turns it off again after a few seconds while the session is locked.
const screenHold = "60"

func wakeScreen(ctx context.Context) (status, msg string) {
	// Declares user activity, like touching the keyboard. It outlives this
	// action on purpose and ends by itself.
	hold := exec.Command("/usr/bin/caffeinate", "-u", "-t", screenHold)
	if err := hold.Start(); err != nil {
		return "failed", "Failed to wake the display: " + err.Error()
	}
	go func() { _ = hold.Wait() }()

	for {
		select {
		case <-ctx.Done():
			return "failed", "The display did not turn on. With the lid closed and no other display there is nothing to turn on."
		case <-time.After(time.Second):
		}
		out, err := exec.CommandContext(ctx, "/usr/sbin/system_profiler", "SPDisplaysDataType").Output()
		if err != nil {
			continue
		}
		if awake, _ := parseMacDisplays(string(out)); awake == 0 {
			continue
		}
		return "succeeded", screenMessage(true, screenLock(ctx))
	}
}

func screenLock(ctx context.Context) lockState {
	root, _ := exec.CommandContext(ctx, "/usr/sbin/ioreg", "-n", "Root", "-d1").Output()
	return parseMacLock(string(root))
}

//go:build linux

package actions

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// Linux actions go through logind (loginctl/systemctl). They never call sudo:
// polkit decides whether the agent's user may suspend/reboot, and a denial is
// reported as a failure rather than worked around.

func platformSupportsLock() bool {
	_, err := exec.LookPath("loginctl")
	return err == nil
}

func platformPowerActions() []string {
	if _, err := exec.LookPath("systemctl"); err != nil {
		return nil
	}
	return []string{"sleep", "restart", "shutdown"}
}

func run(ctx context.Context, name string, args ...string) error {
	out, err := exec.CommandContext(ctx, name, args...).CombinedOutput()
	if err != nil {
		if msg := strings.TrimSpace(string(out)); msg != "" {
			return fmt.Errorf("%w: %s", err, msg)
		}
		return err
	}
	return nil
}

// graphicalSessionID finds the logind session that owns this user's display.
func graphicalSessionID(ctx context.Context) string {
	out, err := exec.CommandContext(ctx, "loginctl", "show-user", strconv.Itoa(os.Getuid()), "-p", "Display", "--value").Output()
	if err == nil {
		if id := strings.TrimSpace(string(out)); id != "" {
			return id
		}
	}
	return strings.TrimSpace(os.Getenv("XDG_SESSION_ID"))
}

func executePlatform(ctx context.Context, actionType string, onBeforeSleep func()) (status, msg string) {
	c, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	switch actionType {
	case "lock_screen":
		sid := graphicalSessionID(c)
		if sid == "" {
			return "failed", "No graphical login session found for this user to lock"
		}
		if err := run(c, "loginctl", "lock-session", sid); err != nil {
			return "failed", "loginctl lock-session failed: " + err.Error()
		}
		return "succeeded", "Lock requested for session " + sid + " (handled by the desktop's screen locker)"

	case "sleep":
		if onBeforeSleep != nil {
			onBeforeSleep()
		}
		if err := run(c, "systemctl", "suspend"); err != nil {
			return "failed", "systemctl suspend was refused: " + err.Error()
		}
		return "succeeded", "Suspend accepted by systemd-logind"

	case "restart":
		if err := run(c, "systemctl", "reboot"); err != nil {
			return "failed", "systemctl reboot was refused: " + err.Error()
		}
		return "succeeded", "Reboot accepted by systemd-logind (disk encryption unlock may be required)"

	case "shutdown":
		if err := run(c, "systemctl", "poweroff"); err != nil {
			return "failed", "systemctl poweroff was refused: " + err.Error()
		}
		return "succeeded", "Power-off accepted by systemd-logind"
	}
	return "unsupported", "Action is not in the agent allowlist"
}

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

func platformSupportsScreenWake() bool { return platformSupportsLock() }
func platformSupportsUnlock() bool     { return platformSupportsLock() }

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

	case "wake_screen":
		sid := graphicalSessionID(c)
		if sid == "" {
			return "failed", "No graphical login session found for this user"
		}
		if !wakeScreen(c) {
			return "failed", "This desktop offers no way to turn its screen on. GNOME, KDE Plasma, Sway, Hyprland, niri and X11 do; other Wayland desktops may with wlopm installed."
		}
		return "succeeded", screenMessage(false, sessionLock(c, sid))

	case "unlock_screen":
		return unlockScreen(c)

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

func sessionLock(ctx context.Context, sid string) lockState {
	out, err := exec.CommandContext(ctx, "loginctl", "show-session", sid, "-p", "LockedHint", "--value").Output()
	if err != nil {
		return lockUnknown
	}
	return parseLockedHint(string(out))
}

// wakeScreen asks the running desktop to turn its display on. It must not use
// org.gnome.ScreenSaver.SetActive(false): GNOME opens the lock with that.
func wakeScreen(ctx context.Context) bool {
	shown, _ := exec.CommandContext(ctx, "systemctl", "--user", "show-environment").Output()
	env := append(os.Environ(), displayEnv(string(shown))...)
	for _, args := range screenCommands(env) {
		if _, err := exec.LookPath(args[0]); err != nil {
			continue
		}
		one, cancel := context.WithTimeout(ctx, 3*time.Second)
		cmd := exec.CommandContext(one, args[0], args[1:]...)
		cmd.Env = env
		err := cmd.Run()
		cancel()
		if err == nil {
			return true
		}
	}
	return false
}

// unlockScreen uses what logind allows every user for their own session. The
// desktop's screen locker decides, so the result is read back.
func unlockScreen(ctx context.Context) (status, msg string) {
	sid := graphicalSessionID(ctx)
	if sid == "" {
		return "failed", "No graphical login session found. After a restart somebody has to sign in first."
	}
	before := sessionLock(ctx, sid)
	wakeScreen(ctx)
	if err := run(ctx, "loginctl", "unlock-session", sid); err != nil {
		return "failed", "loginctl unlock-session failed: " + err.Error()
	}
	switch before {
	case lockOff:
		// Some screen lockers never tell logind, so do not claim more than that.
		return "succeeded", "Unlock requested. The system reported no lock before."
	case lockUnknown:
		return "succeeded", "Unlock requested. This desktop does not say whether it is locked."
	}
	for range 12 {
		if sessionLock(ctx, sid) == lockOff {
			return "succeeded", "Unlocked, the desktop is open"
		}
		select {
		case <-ctx.Done():
			return "failed", "The desktop did not confirm the unlock"
		case <-time.After(250 * time.Millisecond):
		}
	}
	return "failed", "The screen locker of this desktop did not open. It may accept only the password."
}

func screenLock(ctx context.Context) lockState {
	sid := graphicalSessionID(ctx)
	if sid == "" {
		return lockUnknown
	}
	return sessionLock(ctx, sid)
}

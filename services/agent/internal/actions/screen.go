package actions

import (
	"encoding/binary"
	"slices"
	"strings"
)

// Waking the screen and unlocking it are two different things. wake_screen turns
// the display on and leaves the lock alone. unlock_screen exists only where the
// operating system lets a user open their own session without the password
// (logind on Linux), and only after the owner allowed it with --allow-unlock.
// Orbit never keeps or types a system password.

// lockState is what the system says about the session after waking the screen.
type lockState int

const (
	lockUnknown lockState = iota
	lockOn
	lockOff
)

// screenMessage says what a person will find on the screen.
// lit means that the system confirmed the display is on.
func screenMessage(lit bool, s lockState) string {
	msg := "Screen was asked to turn on."
	if lit {
		msg = "Screen is on."
	}
	switch s {
	case lockOn:
		msg += " It is still locked: sign in on the device or through its remote screen."
	case lockOff:
		msg += " It is not locked."
	}
	return msg
}

// parseMacLock reads the lock from `ioreg -n Root -d1`.
func parseMacLock(out string) lockState {
	for line := range strings.Lines(out) {
		if _, value, ok := strings.Cut(line, `"IOConsoleLocked" = `); ok {
			if strings.TrimSpace(value) == "Yes" {
				return lockOn
			}
			return lockOff
		}
	}
	return lockUnknown
}

// parseMacDisplays counts the displays that are on and asleep in
// `system_profiler SPDisplaysDataType`.
func parseMacDisplays(out string) (awake, asleep int) {
	online := 0
	for line := range strings.Lines(out) {
		switch strings.TrimSpace(line) {
		case "Online: Yes":
			online++
		case "Display Asleep: Yes":
			asleep++
		}
	}
	return max(0, online-asleep), asleep
}

// parseWindowsLock reads WTSINFOEXW: a level, padding, then session id, state
// and flags. Only the session on the device's own screen counts, because that
// is the one screen sharing shows.
func parseWindowsLock(b []byte, console uint32) lockState {
	if len(b) < 20 || binary.LittleEndian.Uint32(b) != 1 || binary.LittleEndian.Uint32(b[8:]) != console {
		return lockUnknown
	}
	switch binary.LittleEndian.Uint32(b[16:]) {
	case 0:
		return lockOn
	case 1:
		return lockOff
	}
	return lockUnknown
}

// parseLockedHint reads logind's LockedHint.
func parseLockedHint(out string) lockState {
	switch strings.TrimSpace(out) {
	case "yes":
		return lockOn
	case "no":
		return lockOff
	}
	return lockUnknown
}

// displayEnv keeps the variables of `systemctl --user show-environment` that
// programs need to reach the display. The agent may have started before login.
func displayEnv(out string) []string {
	var env []string
	for line := range strings.Lines(out) {
		line = strings.TrimSpace(line)
		name, value, ok := strings.Cut(line, "=")
		if !ok || value == "" || strings.HasPrefix(value, "$'") {
			continue
		}
		switch name {
		case "DISPLAY", "WAYLAND_DISPLAY", "XAUTHORITY", "XDG_CURRENT_DESKTOP",
			"SWAYSOCK", "HYPRLAND_INSTANCE_SIGNATURE", "NIRI_SOCKET":
			env = append(env, line)
		}
	}
	return env
}

// screenCommands are the fixed ways Linux desktops offer to turn the display on,
// tried in order until one answers. env is what displayEnv kept.
func screenCommands(env []string) [][]string {
	const mutter = "org.gnome.Mutter.DisplayConfig"
	cmds := [][]string{
		{"busctl", "--user", "--auto-start=no", "set-property", mutter, "/org/gnome/Mutter/DisplayConfig", mutter, "PowerSaveMode", "i", "0"},
		{"kscreen-doctor", "--dpms", "on"},
		{"swaymsg", "output * dpms on"},
		{"hyprctl", "dispatch", "dpms", "on"},
		{"niri", "msg", "action", "power-on-monitors"},
		{"wlopm", "--on", "*"}, // other wlroots desktops
	}
	// Under Wayland xset reaches only the compatibility layer and changes nothing.
	if !slices.ContainsFunc(env, func(v string) bool { return strings.HasPrefix(v, "WAYLAND_DISPLAY=") }) {
		cmds = append(cmds, []string{"xset", "dpms", "force", "on"})
	}
	return cmds
}

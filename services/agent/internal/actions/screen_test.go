package actions

import (
	"context"
	"encoding/binary"
	"slices"
	"testing"
)

func TestUnlockNeedsOptIn(t *testing.T) {
	if slices.Contains(SupportedActions(Allow{Power: true}), "unlock_screen") {
		t.Fatal("unlock advertised without --allow-unlock")
	}
	if got := slices.Contains(SupportedActions(Allow{Unlock: true}), "unlock_screen"); got != platformSupportsUnlock() {
		t.Fatalf("unlock advertised=%v, platform supports it=%v", got, platformSupportsUnlock())
	}
	res := Execute(context.Background(), "a", "unlock_screen", Allow{Power: true}, nil)
	if res.Status != "unsupported" {
		t.Fatalf("unlock without opt-in: %+v", res)
	}
}

func TestParseMacLock(t *testing.T) {
	for out, want := range map[string]lockState{
		"  {\n      \"IOConsoleLocked\" = Yes\n  }": lockOn,
		"      \"IOConsoleLocked\" = No\n":          lockOff,
		"":                                          lockUnknown,
	} {
		if got := parseMacLock(out); got != want {
			t.Errorf("%q: got %v, want %v", out, got, want)
		}
	}
}

func TestParseMacDisplays(t *testing.T) {
	tests := []struct {
		out           string
		awake, asleep int
	}{
		{"  Online: Yes\n  Display Asleep: Yes\n", 0, 1},
		{"  Online: Yes\n  Online: Yes\n  Display Asleep: Yes\n", 1, 1},
		{"  Online: Yes\n", 1, 0},
		{"Chipset Model: Apple M4 Pro\n", 0, 0},
	}
	for _, tc := range tests {
		if a, s := parseMacDisplays(tc.out); a != tc.awake || s != tc.asleep {
			t.Errorf("%q: got %d/%d", tc.out, a, s)
		}
	}
}

func TestParseLockedHint(t *testing.T) {
	for out, want := range map[string]lockState{"yes\n": lockOn, "no\n": lockOff, "": lockUnknown} {
		if got := parseLockedHint(out); got != want {
			t.Errorf("%q: got %v, want %v", out, got, want)
		}
	}
}

func TestDisplayEnvKeepsOnlyDisplayVariables(t *testing.T) {
	got := displayEnv("HOME=/home/v\nDISPLAY=:0\nWAYLAND_DISPLAY=wayland-0\nLD_PRELOAD=/tmp/x.so\nXAUTHORITY=\n")
	if want := []string{"DISPLAY=:0", "WAYLAND_DISPLAY=wayland-0"}; !slices.Equal(got, want) {
		t.Fatalf("got %v", got)
	}
}

func TestXsetOnlyWithoutWayland(t *testing.T) {
	has := func(env ...string) bool {
		return slices.ContainsFunc(screenCommands(env), func(c []string) bool { return c[0] == "xset" })
	}
	if !has("DISPLAY=:0") || has("DISPLAY=:0", "WAYLAND_DISPLAY=wayland-0") {
		t.Fatal("xset must be used on X11 only")
	}
}

func TestParseWindowsLock(t *testing.T) {
	info := func(level, session, flags uint32) []byte {
		b := make([]byte, 64)
		binary.LittleEndian.PutUint32(b, level)
		binary.LittleEndian.PutUint32(b[8:], session)
		binary.LittleEndian.PutUint32(b[16:], flags)
		return b
	}
	tests := []struct {
		name string
		b    []byte
		want lockState
	}{
		{"locked", info(1, 2, 0), lockOn},
		{"open", info(1, 2, 1), lockOff},
		{"not known to Windows", info(1, 2, 0xFFFFFFFF), lockUnknown},
		{"another session is on the screen", info(1, 3, 0), lockUnknown},
		{"other level", info(0, 2, 0), lockUnknown},
		{"short", []byte{1}, lockUnknown},
	}
	for _, tc := range tests {
		if got := parseWindowsLock(tc.b, 2); got != tc.want {
			t.Errorf("%s: got %v, want %v", tc.name, got, tc.want)
		}
	}
}

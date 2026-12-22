package metrics

import "testing"

func TestFormatWindowsVersion(t *testing.T) {
	tests := []struct {
		product, display string
		build, ubr       uint32
		want             string
	}{
		{"Windows 10 Pro", "24H2", 26100, 2605, "Windows 11 Pro 24H2 (build 26100.2605)"},
		{"Windows 10 Home", "22H2", 19045, 5131, "Windows 10 Home 22H2 (build 19045.5131)"},
		{"", "", 0, 0, "Windows"},
	}
	for _, tc := range tests {
		if got := formatWindowsVersion(tc.product, tc.display, tc.build, tc.ubr); got != tc.want {
			t.Errorf("formatWindowsVersion(%q,%q,%d,%d) = %q, want %q", tc.product, tc.display, tc.build, tc.ubr, got, tc.want)
		}
	}
}

func TestParsePowerStatus(t *testing.T) {
	// Desktop: AC online, no system battery.
	pct, charging, onAC, none := parsePowerStatus(1, 128, 255)
	if pct != nil || charging != nil || onAC == nil || !*onAC || !none {
		t.Fatalf("desktop: pct=%v charging=%v onAC=%v none=%v", pct, charging, onAC, none)
	}
	// Laptop discharging at 64%.
	pct, charging, onAC, none = parsePowerStatus(0, 1, 64)
	if pct == nil || *pct != 64 || charging == nil || *charging || onAC == nil || *onAC || none {
		t.Fatalf("laptop: pct=%v charging=%v onAC=%v none=%v", pct, charging, onAC, none)
	}
	// Laptop charging (flag 8 | high 1).
	_, charging, _, _ = parsePowerStatus(1, 9, 80)
	if charging == nil || !*charging {
		t.Fatal("expected charging")
	}
	// Fully unknown: nothing is guessed.
	pct, charging, onAC, none = parsePowerStatus(255, 255, 255)
	if pct != nil || charging != nil || onAC != nil || none {
		t.Fatalf("unknown: pct=%v charging=%v onAC=%v none=%v", pct, charging, onAC, none)
	}
}

func TestWindowsCPUTimes(t *testing.T) {
	a := windowsCPUTimes(800, 900, 100) // kernel includes idle
	b := windowsCPUTimes(1000, 1200, 200)
	pct := cpuUsageBetween(a, b)
	if pct == nil || *pct != 50 {
		t.Fatalf("expected 50%%, got %v", pct)
	}
	if filetimeToUint64(1, 1) != 1<<32|1 {
		t.Fatal("filetime combine broken")
	}
}

package metrics

import (
	"testing"
	"testing/fstest"
)

func TestParseProcStatCPUAndUsage(t *testing.T) {
	a, ok := parseProcStatCPU("cpu  100 0 100 700 100 0 0 0 0 0\ncpu0 1 2 3 4\n")
	if !ok || a.idle != 800 || a.total != 1000 {
		t.Fatalf("unexpected first sample: %+v ok=%v", a, ok)
	}
	b, ok := parseProcStatCPU("cpu  150 0 150 850 150 0 0 0 0 0\n")
	if !ok {
		t.Fatal("second sample failed")
	}
	// delta total 300, delta idle 200 -> 33.3% busy
	pct := cpuUsageBetween(a, b)
	if pct == nil || *pct != 33.3 {
		t.Fatalf("expected 33.3, got %v", pct)
	}
	if cpuUsageBetween(b, a) != nil {
		t.Fatal("expected nil for counter going backwards")
	}
	if _, ok := parseProcStatCPU("intr 1 2 3"); ok {
		t.Fatal("expected failure without cpu line")
	}
}

func TestParseMeminfo(t *testing.T) {
	tests := []struct {
		name      string
		in        string
		total     int64
		used      int64
		wantValid bool
	}{
		{"typical", "MemTotal:       16384000 kB\nMemFree:         1000000 kB\nMemAvailable:    4096000 kB\n", 16384000 * 1024, (16384000 - 4096000) * 1024, true},
		{"missing available", "MemTotal: 1000 kB\nMemFree: 10 kB\n", 0, 0, false},
		{"empty", "", 0, 0, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			total, used, ok := parseMeminfo(tc.in)
			if ok != tc.wantValid || total != tc.total || used != tc.used {
				t.Fatalf("got total=%d used=%d ok=%v", total, used, ok)
			}
		})
	}
}

func TestParseUptimeAndLoad(t *testing.T) {
	if up, ok := parseProcUptime("350735.47 234388.90\n"); !ok || up != 350735 {
		t.Fatalf("uptime got %d ok=%v", up, ok)
	}
	l1, l5, l15, ok := parseProcLoadavg("0.52 0.58 0.59 2/1234 56789\n")
	if !ok || l1 != 0.52 || l5 != 0.58 || l15 != 0.59 {
		t.Fatalf("load got %v %v %v ok=%v", l1, l5, l15, ok)
	}
}

func TestParseCPUInfoModel(t *testing.T) {
	x86 := "processor\t: 0\nmodel name\t: AMD Ryzen AI   MAX+ PRO 395\nflags\t: fpu\n"
	if got := parseCPUInfoModel(x86); got != "AMD Ryzen AI MAX+ PRO 395" {
		t.Fatalf("x86 got %q", got)
	}
	arm := "processor\t: 0\nBogoMIPS\t: 108.00\n\nHardware\t: BCM2835\nModel\t\t: Raspberry Pi 5 Model B Rev 1.0\n"
	if got := parseCPUInfoModel(arm); got != "BCM2835" {
		t.Fatalf("arm got %q", got)
	}
}

func TestParseOSRelease(t *testing.T) {
	if got := parseOSRelease("NAME=\"Ubuntu\"\nVERSION=\"24.04.1 LTS (Noble Numbat)\"\nPRETTY_NAME=\"Ubuntu 24.04.1 LTS\"\n"); got != "Ubuntu 24.04.1 LTS" {
		t.Fatalf("got %q", got)
	}
	if got := parseOSRelease("NAME=Fedora\nVERSION=41\n"); got != "Fedora 41" {
		t.Fatalf("got %q", got)
	}
}

func TestReadPowerSupply(t *testing.T) {
	laptop := fstest.MapFS{
		"AC/type":                  {Data: []byte("Mains\n")},
		"AC/online":                {Data: []byte("1\n")},
		"BAT0/type":                {Data: []byte("Battery\n")},
		"BAT0/capacity":            {Data: []byte("76\n")},
		"BAT0/status":              {Data: []byte("Charging\n")},
		"hidpp_battery_0/type":     {Data: []byte("Battery\n")},
		"hidpp_battery_0/scope":    {Data: []byte("Device\n")},
		"hidpp_battery_0/capacity": {Data: []byte("5\n")},
	}
	st := readPowerSupply(laptop)
	if !st.inspected || !st.hasBattery {
		t.Fatalf("expected battery: %+v", st)
	}
	if st.batteryPercent == nil || *st.batteryPercent != 76 {
		t.Fatalf("peripheral battery must be ignored, got %v", st.batteryPercent)
	}
	if st.batteryCharging == nil || !*st.batteryCharging || st.onACPower == nil || !*st.onACPower {
		t.Fatalf("unexpected charge/AC: %+v", st)
	}

	desktop := readPowerSupply(fstest.MapFS{})
	if !desktop.inspected || desktop.hasBattery || desktop.batteryPercent != nil {
		t.Fatalf("desktop should have no battery: %+v", desktop)
	}
}

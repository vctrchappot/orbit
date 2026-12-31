package power

import (
	"context"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func tree(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	for name, text := range files {
		p := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func near(v *float64, want float64) bool { return v != nil && math.Abs(*v-want) < 0.02 }

func TestAppleBattery(t *testing.T) {
	// From a MacBook Pro that got busy half way through the minute.
	t0 := time.Unix(1798205480, 0)
	idle := `"UpdateTime" = 1798205480
	"PowerTelemetryData" = {"AccumulatedSystemLoad"=1508571983,"SystemLoadAccumulatorCount"=1137288,"SystemLoad"=688,"SystemPowerIn"=0}`
	busy := `"UpdateTime" = 1798205542
	"PowerTelemetryData" = {"AccumulatedSystemLoad"=1509920739,"SystemLoadAccumulatorCount"=1137349,"SystemLoad"=39485,"SystemPowerIn"=0}`
	var m Meter
	if r := m.readApple(idle, t0); !near(r.SystemWatts, 0.69) || r.SystemSource != "telemetry" || r.Note != "" {
		t.Fatalf("%+v", r)
	}
	for _, after := range []time.Duration{62, 77} { // the same values again keep the average
		if r := m.readApple(busy, t0.Add(after*time.Second)); !near(r.SystemWatts, 22.11) {
			t.Fatalf("want the average of the minute: %v", *r.SystemWatts)
		}
	}
	if r := m.readApple(busy, t0.Add(time.Hour)); r.SystemWatts != nil || r.Note != "stale" {
		t.Fatalf("an old value was reported as current: %+v", r)
	}
	if r := m.readApple(idle, t0); !near(r.SystemWatts, 0.69) {
		t.Fatalf("a counter that started over: %v", *r.SystemWatts)
	}
	for _, s := range []string{"", `"SystemLoad"=0`} {
		if r := m.readApple(s, t0); r.SystemWatts != nil || r.Note != "no_sensor" {
			t.Fatalf("%q: %+v", s, r)
		}
	}
}

func TestLinuxBatteries(t *testing.T) {
	now := time.Now()
	for name, tc := range map[string]struct {
		files map[string]string
		watts float64
		note  string
	}{
		"two batteries, one without power_now": {map[string]string{
			"class/power_supply/BAT0/type": "Battery", "class/power_supply/BAT0/status": "Discharging", "class/power_supply/BAT0/power_now": "8000000",
			"class/power_supply/BAT1/type": "Battery", "class/power_supply/BAT1/status": "Discharging",
			"class/power_supply/BAT1/current_now": "-500000", "class/power_supply/BAT1/voltage_now": "12000000",
			"class/power_supply/mouse/type": "Battery", "class/power_supply/mouse/scope": "Device", "class/power_supply/mouse/status": "Discharging", "class/power_supply/mouse/power_now": "9000000",
		}, 14, ""},
		"charging says nothing about the draw": {map[string]string{
			"class/power_supply/BAT0/type": "Battery", "class/power_supply/BAT0/status": "Charging", "class/power_supply/BAT0/power_now": "45000000",
		}, 0, "on_mains"},
		"desktop": {map[string]string{}, 0, "no_sensor"},
		"server with a power meter": {map[string]string{
			"class/hwmon/hwmon3/name": "power_meter", "class/hwmon/hwmon3/power1_average": "87000000",
		}, 87, ""},
	} {
		var m Meter
		r := m.readSysfs(tree(t, tc.files), now)
		if r.Note != tc.note || (tc.watts == 0) != (r.SystemWatts == nil) || (tc.watts > 0 && !near(r.SystemWatts, tc.watts)) {
			t.Errorf("%s: %+v", name, r)
		}
	}
}

func TestProcessorCounters(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the names of these counters are no file names there")
	}
	zone := "class/powercap/intel-rapl:0/"
	root := tree(t, map[string]string{
		zone + "name": "package-0", zone + "energy_uj": "990000000", zone + "max_energy_range_uj": "1000000000",
		"class/powercap/intel-rapl:0:0/name": "core", "class/powercap/intel-rapl:0:0/energy_uj": "5",
		"class/powercap/intel-rapl-mmio:0/name": "package-0", "class/powercap/intel-rapl-mmio:0/energy_uj": "5",
	})
	var m Meter
	t0 := time.Now()
	if r := m.readSysfs(root, t0); r.CPUWatts != nil {
		t.Fatal("one reading of a counter is no power", r)
	}
	set := func(v string) {
		if err := os.WriteFile(filepath.Join(root, zone, "energy_uj"), []byte(v), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	set("290000000") // wrapped: 10 J + 290 J in 15 s
	if r := m.readSysfs(root, t0.Add(15*time.Second)); !near(r.CPUWatts, 20) || r.SystemWatts != nil {
		t.Fatalf("%+v", r)
	}
	set("390000000")
	if r := m.readSysfs(root, t0.Add(time.Hour)); r.CPUWatts != nil {
		t.Fatal("a value across a long pause was reported", *r.CPUWatts)
	}
	if os.Geteuid() != 0 {
		if err := os.Chmod(filepath.Join(root, zone, "energy_uj"), 0); err != nil {
			t.Fatal(err)
		}
		if _, err := os.ReadFile(filepath.Join(root, zone, "energy_uj")); err != nil { // Windows ignores the mode
			if r := m.readSysfs(root, t0.Add(time.Hour+15*time.Second)); r.CPUWatts != nil || !r.CPULocked {
				t.Fatalf("%+v", r)
			}
		}
	}
}

func TestWindowsBattery(t *testing.T) {
	if r := fromWindowsBattery(true, true, -12500); !near(r.SystemWatts, 12.5) || r.SystemSource != "battery" {
		t.Fatalf("%+v", r)
	}
	for _, tc := range []struct {
		present, discharging bool
		rate                 int32
		note                 string
	}{{false, false, 0, "no_sensor"}, {true, false, 30000, "on_mains"}, {true, true, math.MinInt32, "no_sensor"}} {
		if r := fromWindowsBattery(tc.present, tc.discharging, tc.rate); r.SystemWatts != nil || r.Note != tc.note {
			t.Errorf("%+v: %+v", tc, r)
		}
	}
}

func TestReadOnThisMachine(t *testing.T) {
	var m Meter
	r := m.Read(context.Background())
	if (r.SystemWatts == nil) == (r.Note == "") {
		t.Fatalf("a missing value needs a reason: %+v", r)
	}
	if r.SystemWatts != nil {
		t.Logf("%.2f W from %s", *r.SystemWatts, r.SystemSource)
	}
}

func TestModelInputs(t *testing.T) {
	var r Reading
	windowsInputs(&r, `{"Clock":3400,"Disk":1000000,"Network":2000000,"CPU":32,"Brightness":0}`)
	if r.ClockMHz != 3400 || r.DiskMB != 1 || r.NetworkMB != 2 || *r.CPUWatts != 32 || *r.Brightness != 0 {
		t.Fatal(r)
	}
	macDisplay(&r, `+-o panel "IOMFBBrightnessLevel" = 30 "limit_max_physical_brightness" = 120 "CurrentPowerState"=1`)
	if *r.Brightness != 25 || !*r.Display {
		t.Fatal(r)
	}
	root := tree(t, map[string]string{"class/backlight/a/actual_brightness": "12", "class/backlight/a/max_brightness": "24", "class/backlight/a/bl_power": "4", "devices/system/cpu/cpu0/cpufreq/scaling_cur_freq": "2300000"})
	var m Meter
	m.linuxInputs(&r, time.Now(), root, "")
	if *r.Display || *r.Brightness != 50 || r.ClockMHz != 2300 {
		t.Fatal(r)
	}
}

func TestLinuxResidency(t *testing.T) {
	root := tree(t, map[string]string{
		"devices/system/cpu/cpu0/cpufreq/scaling_cur_freq": "1000000",
		"devices/system/cpu/cpu1/cpufreq/scaling_cur_freq": "2000000",
		"devices/system/cpu/cpu0/cpuidle/state4/name":      "C6",
		"devices/system/cpu/cpu0/cpuidle/state4/time":      "2000000",
		"lid/LID0/state": "state: closed",
	})
	var m Meter
	var r Reading
	now := time.Now()
	m.hardware(&r, now, root)
	if r.DeepIdle != nil {
		t.Fatal("first sample")
	}
	if err := os.WriteFile(filepath.Join(root, "devices/system/cpu/cpu0/cpuidle/state4/time"), []byte("2800000"), 0600); err != nil {
		t.Fatal(err)
	}
	m.hardware(&r, now.Add(time.Second), root)
	readLid(&r, filepath.Join(root, "lid"))
	if r.ClockMHz != 1500 || !near(r.DeepIdle, 80) || r.LidClosed == nil || !*r.LidClosed {
		t.Fatal(r)
	}
}

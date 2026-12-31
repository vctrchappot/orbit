package power

import (
	"encoding/json"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

type activity struct {
	disk, network float64
	at            time.Time
}

func (m *Meter) rates(r *Reading, now time.Time, disk, network float64) {
	prev := m.activity
	m.activity = activity{disk, network, now}
	if dt := now.Sub(prev.at).Seconds(); dt >= 1 && dt <= 120 {
		if prev.disk > 0 {
			r.DiskMB = max(0, (disk-prev.disk)/dt/1e6)
		}
		if prev.network > 0 {
			r.NetworkMB = max(0, (network-prev.network)/dt/1e6)
		}
	}
}
func numeric(s string) float64 { v, _ := strconv.ParseFloat(s, 64); return v }

func (m *Meter) linuxInputs(r *Reading, now time.Time, root, network string) {
	m.hardware(r, now, root)
	switch readTrim(root, "class/dmi/id/chassis_type") {
	case "8", "9", "10", "14", "30", "31", "32":
		r.Chassis = "laptop"
	case "3", "4", "5", "6", "7":
		r.Chassis = "desktop"
	}
	zones, _ := filepath.Glob(filepath.Join(root, "class/powercap/*rapl*:*"))
	for _, z := range zones {
		if raplPackageRe.MatchString(readTrim(z, "name")) && readTrim(z, "constraint_0_name") == "long_term" && !strings.Contains(z, "mmio") {
			v, _ := readNumber(z, "constraint_0_power_limit_uw")
			r.TDP += v / 1e6
		}
	}
	panels, _ := filepath.Glob(filepath.Join(root, "class/backlight/*"))
	for _, panel := range panels {
		if state := readTrim(panel, "bl_power"); state != "" {
			on := state == "0"
			r.Display = &on
		}
		v, ok := readNumber(panel, "actual_brightness")
		limit, _ := readNumber(panel, "max_brightness")
		if ok && limit > 0 {
			pct := 100 * v / limit
			r.Brightness = &pct
			break
		}
	}
	var disk, net float64
	drives, _ := filepath.Glob(filepath.Join(root, "block/*"))
	for _, drive := range drives {
		if strings.HasPrefix(filepath.Base(drive), "loop") || strings.HasPrefix(filepath.Base(drive), "dm-") {
			continue
		}
		if readTrim(drive, "device/type") != "5" && readTrim(drive, "device/power/runtime_status") != "" {
			if readTrim(drive, "device/power/runtime_status") == "suspended" {
				r.Suspended++
			} else {
				switch readTrim(drive, "queue/rotational") {
				case "1":
					r.HDD++
				case "0":
					r.SSD++
				}
			}
		}
		if f := strings.Fields(readTrim(drive, "stat")); len(f) >= 7 {
			disk += 512 * (numeric(f[2]) + numeric(f[6]))
		}
	}
	for _, line := range strings.Split(network, "\n") {
		if f := strings.Fields(line); len(f) == 17 && f[0] != "lo:" {
			net += numeric(f[1]) + numeric(f[9])
		}
	}
	m.rates(r, now, disk, net)
}

func (m *Meter) macInputs(r *Reading, now time.Time, io, network string) {
	var disk, net float64
	if f := strings.Fields(io); len(f) > 0 {
		disk = numeric(f[len(f)-1]) * 1024 * 1024
	}
	for _, line := range strings.Split(network, "\n") {
		if f := strings.Fields(line); len(f) >= 10 && strings.HasPrefix(f[0], "en") && strings.HasPrefix(f[2], "<Link") {
			net += numeric(f[len(f)-5]) + numeric(f[len(f)-2])
		}
	}
	m.rates(r, now, disk, net)
}

func windowsInputs(r *Reading, out string) {
	var v struct {
		Clock, Disk, Network float64
		Brightness, CPU      *float64
	}
	if json.Unmarshal([]byte(out), &v) != nil {
		return
	}
	r.ClockMHz, r.Brightness, r.DiskMB, r.NetworkMB = v.Clock, v.Brightness, v.Disk/1e6, v.Network/1e6
	if v.CPU != nil && *v.CPU > 0 && *v.CPU < maxWatts {
		r.CPUWatts, r.CPUSource = v.CPU, "LibreHardwareMonitor"
	}
}

var (
	panelBrightness = regexp.MustCompile(`"IOMFBBrightnessLevel"\s*=\s*(\d+)`)
	panelMax        = regexp.MustCompile(`"limit_max_physical_brightness"\s*=\s*(\d+)`)
	panelPower      = regexp.MustCompile(`"CurrentPowerState"\s*=\s*(\d+)`)
)

func macDisplay(r *Reading, out string) {
	for _, entry := range strings.Split(out, "+-o ") {
		limit := number(panelMax, entry)
		if limit == 0 {
			continue
		}
		if level := number(panelBrightness, entry); panelBrightness.MatchString(entry) && level <= limit {
			pct := 100 * float64(level) / float64(limit)
			r.Brightness = &pct
		}
		if panelPower.MatchString(entry) {
			on := number(panelPower, entry) > 0
			r.Display = &on
		}
		return
	}
}

func readLid(r *Reading, root string) {
	paths, _ := filepath.Glob(filepath.Join(root, "*/state"))
	for _, p := range paths {
		f := strings.Fields(readTrim(p))
		if len(f) == 2 && (f[1] == "closed" || f[1] == "open") {
			closed := f[1] == "closed"
			r.LidClosed = &closed
			return
		}
	}
}

// Use interval deltas for deep idle residency. A changed CPU count or a
// counter reset invalidates the interval.
func (m *Meter) hardware(r *Reading, now time.Time, root string) {
	paths := func(pattern string) []string { p, _ := filepath.Glob(filepath.Join(root, pattern)); return p }
	var total uint64
	var count, clocks int
	r.ClockMHz = 0
	for _, cpu := range paths("devices/system/cpu/cpu[0-9]*") {
		if readTrim(cpu, "online") == "0" {
			continue
		}
		if v, ok := readNumber(cpu, "cpufreq/scaling_cur_freq"); ok && v > 0 {
			r.ClockMHz += v / 1000
			clocks++
		}
		if v, ok := readNumber(cpu, "cpufreq/cpuinfo_max_freq"); ok {
			r.MaxMHz = max(r.MaxMHz, v/1000)
		}
		states, _ := filepath.Glob(filepath.Join(cpu, "cpuidle/state*"))
		seen := false
		for _, state := range states {
			name := strings.Split(readTrim(state, "name"), "-")[0]
			n, err := strconv.Atoi(strings.TrimPrefix(name, "C"))
			if !strings.HasPrefix(name, "C") || err != nil || n < 3 {
				continue
			}
			if v, err := strconv.ParseUint(readTrim(state, "time"), 10, 64); err == nil {
				total += v
				seen = true
			}
		}
		if seen {
			count++
		}
	}
	if clocks > 0 {
		r.ClockMHz /= float64(clocks)
	}
	if dt := now.Sub(m.idle.at); dt >= time.Second && dt <= 2*time.Minute && count > 0 && count == m.idleCPUs && total >= m.idle.micro {
		pct := 100 * float64(total-m.idle.micro) / float64(dt.Microseconds()) / float64(count)
		if pct <= 101 {
			pct = min(100, pct)
			r.DeepIdle = &pct
		}
	}
	m.idle, m.idleCPUs = counter{total, now}, count
	for _, dir := range paths("class/hwmon/hwmon*") {
		switch readTrim(dir, "name") {
		case "coretemp", "k10temp":
			temps, _ := filepath.Glob(filepath.Join(dir, "temp*_input"))
			for _, p := range temps {
				if v, ok := readNumber(p); ok && v > 0 && v < 130000 {
					r.TempC = max(r.TempC, v/1000)
				}
			}
		}
	}
	for _, dir := range paths("class/net/*") {
		if readTrim(dir, "type") == "1" && readTrim(dir, "operstate") == "up" && readTrim(dir, "device/vendor") != "" && readTrim(dir, "wireless/status") == "" {
			if v, ok := readNumber(dir, "speed"); ok && v > 0 {
				r.LinkMbps = max(r.LinkMbps, v)
			}
		}
	}
	for _, dir := range paths("bus/pci/devices/*") {
		if readTrim(dir, "vendor") == "0x10de" && strings.HasPrefix(readTrim(dir, "class"), "0x03") && readTrim(dir, "power/runtime_status") == "active" {
			r.ActiveNvidia = true
		}
	}
}

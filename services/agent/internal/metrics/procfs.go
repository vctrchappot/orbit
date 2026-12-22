package metrics

// Pure parsers for Linux procfs/sysfs data. They live in an untagged file so they
// are unit-tested on every development platform, not only on Linux hosts.

import (
	"bufio"
	"io/fs"
	"math"
	"sort"
	"strconv"
	"strings"
)

// cpuTimes is an aggregate CPU time sample in arbitrary but consistent units.
type cpuTimes struct {
	idle  uint64
	total uint64
}

// cpuUsageBetween returns busy percentage between two samples, or nil when the
// samples are unusable (counter reset, no elapsed time).
func cpuUsageBetween(a, b cpuTimes) *float64 {
	if b.total <= a.total || b.idle < a.idle {
		return nil
	}
	dt := float64(b.total - a.total)
	di := float64(b.idle - a.idle)
	if di > dt {
		return nil
	}
	pct := math.Round((1-di/dt)*1000) / 10
	pct = math.Max(0, math.Min(100, pct))
	return &pct
}

// parseProcStatCPU parses the aggregate "cpu" line of /proc/stat.
// idle = idle + iowait; total = user+nice+system+idle+iowait+irq+softirq+steal.
// guest/guest_nice are already included in user/nice and are not double counted.
func parseProcStatCPU(data string) (cpuTimes, bool) {
	for _, line := range strings.Split(data, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 5 || fields[0] != "cpu" {
			continue
		}
		var vals [8]uint64
		n := 0
		for i := 1; i < len(fields) && n < 8; i++ {
			v, err := strconv.ParseUint(fields[i], 10, 64)
			if err != nil {
				return cpuTimes{}, false
			}
			vals[n] = v
			n++
		}
		var total uint64
		for i := 0; i < n; i++ {
			total += vals[i]
		}
		idle := vals[3]
		if n > 4 {
			idle += vals[4]
		}
		return cpuTimes{idle: idle, total: total}, true
	}
	return cpuTimes{}, false
}

// parseMeminfo returns total and used bytes from /proc/meminfo. Used is
// MemTotal - MemAvailable (the kernel's own estimate, kernel >= 3.14).
func parseMeminfo(data string) (total, used int64, ok bool) {
	vals := map[string]int64{}
	sc := bufio.NewScanner(strings.NewReader(data))
	for sc.Scan() {
		key, rest, found := strings.Cut(sc.Text(), ":")
		if !found {
			continue
		}
		f := strings.Fields(rest)
		if len(f) == 0 {
			continue
		}
		v, err := strconv.ParseInt(f[0], 10, 64)
		if err != nil {
			continue
		}
		if len(f) > 1 && strings.EqualFold(f[1], "kB") {
			v *= 1024
		}
		vals[key] = v
	}
	total, hasTotal := vals["MemTotal"]
	avail, hasAvail := vals["MemAvailable"]
	if !hasTotal || !hasAvail || total <= 0 || avail > total {
		return 0, 0, false
	}
	return total, total - avail, true
}

// parseProcUptime returns whole seconds since boot from /proc/uptime.
func parseProcUptime(data string) (int64, bool) {
	f := strings.Fields(data)
	if len(f) == 0 {
		return 0, false
	}
	v, err := strconv.ParseFloat(f[0], 64)
	if err != nil || v < 0 {
		return 0, false
	}
	return int64(v), true
}

// parseProcLoadavg parses the first three fields of /proc/loadavg.
func parseProcLoadavg(data string) (l1, l5, l15 float64, ok bool) {
	return parseLoadFields(strings.Fields(data))
}

func parseLoadFields(f []string) (l1, l5, l15 float64, ok bool) {
	if len(f) < 3 {
		return 0, 0, 0, false
	}
	var err1, err2, err3 error
	l1, err1 = strconv.ParseFloat(f[0], 64)
	l5, err2 = strconv.ParseFloat(f[1], 64)
	l15, err3 = strconv.ParseFloat(f[2], 64)
	if err1 != nil || err2 != nil || err3 != nil {
		return 0, 0, 0, false
	}
	return l1, l5, l15, true
}

// parseCPUInfoModel extracts a human-readable CPU model from /proc/cpuinfo,
// covering x86 ("model name") and common ARM layouts ("Model", "Hardware").
func parseCPUInfoModel(data string) string {
	var fallback string
	for _, line := range strings.Split(data, "\n") {
		key, val, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		key = strings.TrimSpace(key)
		val = strings.TrimSpace(val)
		if val == "" {
			continue
		}
		switch key {
		case "model name":
			return strings.Join(strings.Fields(val), " ")
		case "Model", "Hardware":
			if fallback == "" {
				fallback = val
			}
		}
	}
	return fallback
}

// parseOSRelease returns PRETTY_NAME (or NAME VERSION) from /etc/os-release.
func parseOSRelease(data string) string {
	vals := map[string]string{}
	for _, line := range strings.Split(data, "\n") {
		k, v, ok := strings.Cut(strings.TrimSpace(line), "=")
		if !ok || strings.HasPrefix(k, "#") {
			continue
		}
		if uq, err := strconv.Unquote(v); err == nil {
			v = uq
		} else {
			v = strings.Trim(v, `"'`)
		}
		vals[k] = v
	}
	if p := vals["PRETTY_NAME"]; p != "" {
		return p
	}
	return strings.TrimSpace(vals["NAME"] + " " + vals["VERSION"])
}

// powerSupplyState is what /sys/class/power_supply tells us about batteries and AC.
type powerSupplyState struct {
	batteryPercent  *float64
	batteryCharging *bool
	onACPower       *bool
	hasBattery      bool
	inspected       bool // true when the power_supply class was readable at all
}

// readPowerSupply inspects a /sys/class/power_supply tree. Peripheral batteries
// (mice, keyboards; scope=Device) are ignored. Multiple system batteries are
// averaged weighted equally, which matches how desktop environments report them.
func readPowerSupply(fsys fs.FS) powerSupplyState {
	var st powerSupplyState
	entries, err := fs.ReadDir(fsys, ".")
	if err != nil {
		return st
	}
	st.inspected = true
	read := func(dir, name string) string {
		b, err := fs.ReadFile(fsys, dir+"/"+name)
		if err != nil {
			return ""
		}
		return strings.TrimSpace(string(b))
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		names = append(names, e.Name())
	}
	sort.Strings(names)

	var pctSum float64
	var pctN int
	anyCharging, anyStatus := false, false
	acSeen, acOnline := false, false
	for _, dir := range names {
		switch read(dir, "type") {
		case "Battery":
			if strings.EqualFold(read(dir, "scope"), "Device") {
				continue
			}
			st.hasBattery = true
			if v, err := strconv.ParseFloat(read(dir, "capacity"), 64); err == nil && v >= 0 && v <= 100 {
				pctSum += v
				pctN++
			}
			switch read(dir, "status") {
			case "Charging":
				anyCharging, anyStatus = true, true
			case "Discharging", "Full", "Not charging":
				anyStatus = true
			}
		case "Mains", "USB", "USB_C", "USB_PD":
			if on := read(dir, "online"); on != "" {
				acSeen = true
				if on == "1" {
					acOnline = true
				}
			}
		}
	}
	if pctN > 0 {
		v := math.Round(pctSum/float64(pctN)*10) / 10
		st.batteryPercent = &v
	}
	if anyStatus {
		st.batteryCharging = &anyCharging
	}
	if acSeen {
		st.onACPower = &acOnline
	}
	return st
}

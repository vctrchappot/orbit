//go:build darwin

package metrics

import (
	"context"
	"math"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var (
	bootTimeRe = regexp.MustCompile(`sec\s*=\s*(\d+)`)
	cpuIdleRe  = regexp.MustCompile(`(\d+(?:\.\d+)?)%\s*idle`)
	vmPageSzRe = regexp.MustCompile(`page size of (\d+) bytes`)
	battPctRe  = regexp.MustCompile(`(\d+)%`)
)

func runCmd(ctx context.Context, name string, args ...string) string {
	c, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	out, err := exec.CommandContext(c, name, args...).Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

func collectPlatform(ctx context.Context, s *Snapshot) {
	if pName := runCmd(ctx, "sw_vers", "-productName"); pName != "" {
		if pVer := runCmd(ctx, "sw_vers", "-productVersion"); pVer != "" {
			s.OSVersion = pName + " " + pVer
		}
	}
	if cpu := runCmd(ctx, "sysctl", "-n", "machdep.cpu.brand_string"); cpu != "" {
		s.CPUModel = cpu
	}
	if memRaw := runCmd(ctx, "sysctl", "-n", "hw.memsize"); memRaw != "" {
		if total, err := strconv.ParseInt(memRaw, 10, 64); err == nil && total > 0 {
			s.MemoryTotalBytes = &total
		}
	}
	if used := parseVMStatUsedBytes(runCmd(ctx, "vm_stat")); used != nil {
		s.MemoryUsedBytes = used
	}
	if loadRaw := runCmd(ctx, "sysctl", "-n", "vm.loadavg"); loadRaw != "" {
		if l1, l5, l15, ok := parseLoadAvg(loadRaw); ok {
			s.LoadAvg1, s.LoadAvg5, s.LoadAvg15 = &l1, &l5, &l15
		}
	}
	if bootRaw := runCmd(ctx, "sysctl", "-n", "kern.boottime"); bootRaw != "" {
		if m := bootTimeRe.FindStringSubmatch(bootRaw); len(m) == 2 {
			if sec, err := strconv.ParseInt(m[1], 10, 64); err == nil && sec > 0 {
				bt := time.Unix(sec, 0).UTC()
				up := int64(time.Since(bt).Seconds())
				if up >= 0 {
					s.UptimeSeconds = &up
				}
				s.BootTime = bt.Format(time.RFC3339)
			}
		}
	}
	if cpuRaw := runCmd(ctx, "top", "-l", "1", "-n", "0", "-s", "0"); cpuRaw != "" {
		if pct := parseTopCPUUsage(cpuRaw); pct != nil {
			s.CPUUsagePercent = pct
		}
	}
	if battRaw := runCmd(ctx, "pmset", "-g", "batt"); battRaw != "" {
		if pct, charging, onAC, ok := parsePMSetBattery(battRaw); ok {
			s.BatteryPercent = pct
			s.BatteryCharging = charging
			s.OnACPower = onAC
			if pct == nil && !strings.Contains(battRaw, "InternalBattery") {
				s.batteryKnownAbsent = true
			}
		}
	}

	if total, used, ok := diskUsage("/"); ok {
		s.DiskTotalBytes = &total
		s.DiskUsedBytes = &used
	}
}

func platformMetrics() []string {
	return []string{"cpu", "memory", "disk", "uptime", "load", "battery", "network"}
}

func parseLoadAvg(raw string) (float64, float64, float64, bool) {
	cleaned := strings.Trim(raw, "{} \t\n")
	fields := strings.Fields(cleaned)
	if len(fields) < 3 {
		return 0, 0, 0, false
	}
	l1, e1 := strconv.ParseFloat(fields[0], 64)
	l5, e2 := strconv.ParseFloat(fields[1], 64)
	l15, e3 := strconv.ParseFloat(fields[2], 64)
	if e1 != nil || e2 != nil || e3 != nil {
		return 0, 0, 0, false
	}
	return l1, l5, l15, true
}

func parseTopCPUUsage(out string) *float64 {
	m := cpuIdleRe.FindStringSubmatch(out)
	if len(m) != 2 {
		return nil
	}
	idle, err := strconv.ParseFloat(m[1], 64)
	if err != nil {
		return nil
	}
	used := math.Max(0, math.Min(100, math.Round((100-idle)*10)/10))
	return &used
}

func parseVMStatUsedBytes(out string) *int64 {
	if out == "" {
		return nil
	}
	pageSize := int64(16384)
	if m := vmPageSzRe.FindStringSubmatch(out); len(m) == 2 {
		if ps, err := strconv.ParseInt(m[1], 10, 64); err == nil && ps > 0 {
			pageSize = ps
		}
	}
	var pages int64
	for _, line := range strings.Split(out, "\n") {
		for _, key := range []string{"Pages active:", "Pages wired down:", "Pages occupied by compressor:"} {
			if strings.HasPrefix(line, key) {
				val := strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(line, key), "."))
				if n, err := strconv.ParseInt(val, 10, 64); err == nil {
					pages += n
				}
			}
		}
	}
	if pages <= 0 {
		return nil
	}
	used := pages * pageSize
	return &used
}

func parsePMSetBattery(out string) (pct *float64, charging *bool, onAC *bool, ok bool) {
	ac := strings.Contains(out, "'AC Power'")
	onAC = &ac
	ok = true

	m := battPctRe.FindStringSubmatch(out)
	if len(m) == 2 {
		if v, err := strconv.ParseFloat(m[1], 64); err == nil {
			pct = &v
		}
	}
	ch := strings.Contains(strings.ToLower(out), "; charging;")
	charging = &ch
	return pct, charging, onAC, ok
}

//go:build linux

package metrics

import (
	"context"
	"os"
	"time"
)

const cpuSampleWindow = 400 * time.Millisecond

func readFile(path string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return string(b)
}

func collectPlatform(ctx context.Context, s *Snapshot) {
	if v := parseOSRelease(readFile("/etc/os-release")); v != "" {
		s.OSVersion = v
	} else if v := parseOSRelease(readFile("/usr/lib/os-release")); v != "" {
		s.OSVersion = v
	}
	if m := parseCPUInfoModel(readFile("/proc/cpuinfo")); m != "" {
		s.CPUModel = m
	}
	if total, used, ok := parseMeminfo(readFile("/proc/meminfo")); ok {
		s.MemoryTotalBytes, s.MemoryUsedBytes = &total, &used
	}
	if up, ok := parseProcUptime(readFile("/proc/uptime")); ok {
		s.UptimeSeconds = &up
		s.BootTime = time.Now().Add(-time.Duration(up) * time.Second).UTC().Format(time.RFC3339)
	}
	if l1, l5, l15, ok := parseProcLoadavg(readFile("/proc/loadavg")); ok {
		s.LoadAvg1, s.LoadAvg5, s.LoadAvg15 = &l1, &l5, &l15
	}
	if total, used, ok := diskUsage("/"); ok {
		s.DiskTotalBytes, s.DiskUsedBytes = &total, &used
	}

	ps := readPowerSupply(os.DirFS("/sys/class/power_supply"))
	s.BatteryPercent, s.BatteryCharging, s.OnACPower = ps.batteryPercent, ps.batteryCharging, ps.onACPower
	if ps.inspected && !ps.hasBattery {
		s.batteryKnownAbsent = true
	}

	// CPU usage needs two samples; keep the window short so heartbeats stay snappy.
	if a, ok := parseProcStatCPU(readFile("/proc/stat")); ok {
		t := time.NewTimer(cpuSampleWindow)
		defer t.Stop()
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		if b, ok := parseProcStatCPU(readFile("/proc/stat")); ok {
			s.CPUUsagePercent = cpuUsageBetween(a, b)
		}
	}
}

func platformMetrics() []string {
	return []string{"cpu", "memory", "disk", "uptime", "load", "battery", "network"}
}

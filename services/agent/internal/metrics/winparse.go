package metrics

// Pure helpers for the Windows collector. Untagged so they are unit-tested on
// every development platform.

import (
	"fmt"
	"strconv"
	"strings"
)

// windows11MinBuild is the first Windows 11 build. The registry ProductName still
// reads "Windows 10 ..." on Windows 11, so the build number is authoritative.
const windows11MinBuild = 22000

// formatWindowsVersion builds e.g. "Windows 11 Pro 24H2 (build 26100.2605)".
func formatWindowsVersion(productName, displayVersion string, build, ubr uint32) string {
	name := strings.TrimSpace(productName)
	if name == "" {
		name = "Windows"
	}
	if build >= windows11MinBuild && strings.HasPrefix(name, "Windows 10") {
		name = "Windows 11" + strings.TrimPrefix(name, "Windows 10")
	}
	parts := []string{name}
	if dv := strings.TrimSpace(displayVersion); dv != "" {
		parts = append(parts, dv)
	}
	if build > 0 {
		b := strconv.FormatUint(uint64(build), 10)
		if ubr > 0 {
			b += "." + strconv.FormatUint(uint64(ubr), 10)
		}
		parts = append(parts, fmt.Sprintf("(build %s)", b))
	}
	return strings.Join(parts, " ")
}

// Win32 SYSTEM_POWER_STATUS sentinel values.
const (
	acLineOffline     = 0
	acLineOnline      = 1
	batteryFlagCharge = 8
	batteryFlagNone   = 128
	batteryUnknown    = 255
)

// parsePowerStatus interprets SYSTEM_POWER_STATUS fields. Unknown values are
// returned as nil rather than guessed.
func parsePowerStatus(acLine, batteryFlag, lifePercent byte) (pct *float64, charging, onAC *bool, noBattery bool) {
	switch acLine {
	case acLineOffline, acLineOnline:
		v := acLine == acLineOnline
		onAC = &v
	}
	if batteryFlag == batteryUnknown {
		return pct, nil, onAC, false
	}
	if batteryFlag&batteryFlagNone != 0 {
		return nil, nil, onAC, true
	}
	if lifePercent <= 100 {
		v := float64(lifePercent)
		pct = &v
	}
	c := batteryFlag&batteryFlagCharge != 0
	charging = &c
	return pct, charging, onAC, false
}

// filetimeToUint64 combines the two halves of a Win32 FILETIME (100ns ticks).
func filetimeToUint64(low, high uint32) uint64 {
	return uint64(high)<<32 | uint64(low)
}

// windowsCPUTimes converts GetSystemTimes output to a cpuTimes sample.
// Kernel time already includes idle time, so total = kernel + user.
func windowsCPUTimes(idle, kernel, user uint64) cpuTimes {
	return cpuTimes{idle: idle, total: kernel + user}
}

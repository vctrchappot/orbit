//go:build windows

package metrics

import (
	"context"
	"os"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

const cpuSampleWindow = 400 * time.Millisecond

var (
	kernel32                 = windows.NewLazySystemDLL("kernel32.dll")
	procGlobalMemoryStatusEx = kernel32.NewProc("GlobalMemoryStatusEx")
	procGetSystemTimes       = kernel32.NewProc("GetSystemTimes")
	procGetSystemPowerStatus = kernel32.NewProc("GetSystemPowerStatus")
	procGetTickCount64       = kernel32.NewProc("GetTickCount64")
)

// memoryStatusEx mirrors MEMORYSTATUSEX.
type memoryStatusEx struct {
	Length               uint32
	MemoryLoad           uint32
	TotalPhys            uint64
	AvailPhys            uint64
	TotalPageFile        uint64
	AvailPageFile        uint64
	TotalVirtual         uint64
	AvailVirtual         uint64
	AvailExtendedVirtual uint64
}

// systemPowerStatus mirrors SYSTEM_POWER_STATUS.
type systemPowerStatus struct {
	ACLineStatus        byte
	BatteryFlag         byte
	BatteryLifePercent  byte
	SystemStatusFlag    byte
	BatteryLifeTime     uint32
	BatteryFullLifeTime uint32
}

func collectPlatform(ctx context.Context, s *Snapshot) {
	s.OSVersion = windowsVersion()
	if m := cpuModel(); m != "" {
		s.CPUModel = m
	}

	var ms memoryStatusEx
	ms.Length = uint32(unsafe.Sizeof(ms))
	if r, _, _ := procGlobalMemoryStatusEx.Call(uintptr(unsafe.Pointer(&ms))); r != 0 && ms.TotalPhys > 0 {
		total := int64(ms.TotalPhys)
		used := int64(ms.TotalPhys - ms.AvailPhys)
		s.MemoryTotalBytes, s.MemoryUsedBytes = &total, &used
	}

	if r, _, _ := procGetTickCount64.Call(); r != 0 {
		up := int64(r / 1000)
		s.UptimeSeconds = &up
		s.BootTime = time.Now().Add(-time.Duration(up) * time.Second).UTC().Format(time.RFC3339)
	}

	drive := os.Getenv("SystemDrive")
	if drive == "" {
		drive = "C:"
	}
	if p, err := windows.UTF16PtrFromString(strings.TrimRight(drive, `\`) + `\`); err == nil {
		var freeToCaller, total, totalFree uint64
		if err := windows.GetDiskFreeSpaceEx(p, &freeToCaller, &total, &totalFree); err == nil && total > 0 {
			t := int64(total)
			u := int64(total - totalFree)
			s.DiskTotalBytes, s.DiskUsedBytes = &t, &u
		}
	}

	var ps systemPowerStatus
	if r, _, _ := procGetSystemPowerStatus.Call(uintptr(unsafe.Pointer(&ps))); r != 0 {
		pct, charging, onAC, none := parsePowerStatus(ps.ACLineStatus, ps.BatteryFlag, ps.BatteryLifePercent)
		s.BatteryPercent, s.BatteryCharging, s.OnACPower = pct, charging, onAC
		s.batteryKnownAbsent = none
	}

	// Windows has no load average; it is intentionally omitted, not approximated.
	if a, ok := systemTimes(); ok {
		t := time.NewTimer(cpuSampleWindow)
		defer t.Stop()
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		if b, ok := systemTimes(); ok {
			s.CPUUsagePercent = cpuUsageBetween(a, b)
		}
	}
}

func systemTimes() (cpuTimes, bool) {
	var idle, kernel, user windows.Filetime
	r, _, _ := procGetSystemTimes.Call(
		uintptr(unsafe.Pointer(&idle)),
		uintptr(unsafe.Pointer(&kernel)),
		uintptr(unsafe.Pointer(&user)),
	)
	if r == 0 {
		return cpuTimes{}, false
	}
	return windowsCPUTimes(
		filetimeToUint64(idle.LowDateTime, idle.HighDateTime),
		filetimeToUint64(kernel.LowDateTime, kernel.HighDateTime),
		filetimeToUint64(user.LowDateTime, user.HighDateTime),
	), true
}

func windowsVersion() string {
	vi := windows.RtlGetVersion()
	build := vi.BuildNumber
	var product, display string
	var ubr uint64
	if k, err := registry.OpenKey(registry.LOCAL_MACHINE, `SOFTWARE\Microsoft\Windows NT\CurrentVersion`, registry.QUERY_VALUE); err == nil {
		product, _, _ = k.GetStringValue("ProductName")
		if display, _, _ = k.GetStringValue("DisplayVersion"); display == "" {
			display, _, _ = k.GetStringValue("ReleaseId")
		}
		ubr, _, _ = k.GetIntegerValue("UBR")
		k.Close()
	}
	return formatWindowsVersion(product, display, build, uint32(ubr))
}

func cpuModel() string {
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, `HARDWARE\DESCRIPTION\System\CentralProcessor\0`, registry.QUERY_VALUE)
	if err != nil {
		return ""
	}
	defer k.Close()
	v, _, err := k.GetStringValue("ProcessorNameString")
	if err != nil {
		return ""
	}
	return strings.Join(strings.Fields(v), " ")
}

func platformMetrics() []string {
	return []string{"cpu", "memory", "disk", "uptime", "battery", "network"}
}

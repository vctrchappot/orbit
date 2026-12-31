//go:build windows

package power

import (
	"context"
	"github.com/vctr/compute-hub/services/agent/internal/sysexec"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

var callNtPowerInformation = windows.NewLazySystemDLL("powrprof.dll").NewProc("CallNtPowerInformation")

// systemBatteryState mirrors SYSTEM_BATTERY_STATE.
type systemBatteryState struct {
	AcOnLine          uint8
	BatteryPresent    uint8
	Charging          uint8
	Discharging       uint8
	Spare1            [3]uint8
	Tag               uint8
	MaxCapacity       uint32
	RemainingCapacity uint32
	Rate              int32 // mW; negative while discharging
	EstimatedTime     uint32
	DefaultAlert1     uint32
	DefaultAlert2     uint32
}

const systemBatteryStateLevel = 5

func (m *Meter) readPlatform(ctx context.Context, _ time.Time) Reading {
	r := windowsBattery()
	const query = `$ErrorActionPreference='SilentlyContinue'
 $cpu=Get-CimInstance -Namespace root/LibreHardwareMonitor -ClassName Sensor -Filter "SensorType='Power' AND Name='CPU Package'" | Select-Object -First 1
 $display=Get-CimInstance -Namespace root/wmi -ClassName WmiMonitorBrightness | Where-Object Active | Select-Object -First 1
 $proc=Get-CimInstance Win32_Processor | Select-Object -First 1
 $disk=Get-CimInstance Win32_PerfFormattedData_PerfDisk_PhysicalDisk -Filter "Name='_Total'"
 $net=Get-CimInstance Win32_PerfFormattedData_Tcpip_NetworkInterface | Measure-Object BytesTotalPersec -Sum
 @{Clock=$proc.CurrentClockSpeed;CPU=$cpu.Value;Brightness=$display.CurrentBrightness;Disk=[double]$disk.DiskBytesPersec;Network=$net.Sum}|ConvertTo-Json -Compress`
	if out, err := sysexec.Output(ctx, 4*time.Second, "powershell.exe", "-NoProfile", "-NonInteractive", "-Command", query); err == nil {
		windowsInputs(&r, out)
	}
	return r
}
func windowsBattery() Reading {
	var st systemBatteryState
	if callNtPowerInformation.Find() != nil {
		return Reading{Note: "no_sensor"}
	}
	status, _, _ := callNtPowerInformation.Call(systemBatteryStateLevel, 0, 0, uintptr(unsafe.Pointer(&st)), unsafe.Sizeof(st))
	if status != 0 {
		return Reading{Note: "no_sensor"}
	}
	return fromWindowsBattery(st.BatteryPresent != 0, st.Discharging != 0 && st.AcOnLine == 0, st.Rate)
}

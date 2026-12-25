//go:build windows

package power

import (
	"context"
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

func (m *Meter) readPlatform(context.Context, time.Time) Reading {
	var st systemBatteryState
	if callNtPowerInformation.Find() != nil {
		return Reading{Note: "no_sensor"}
	}
	status, _, _ := callNtPowerInformation.Call(systemBatteryStateLevel, 0, 0, uintptr(unsafe.Pointer(&st)), unsafe.Sizeof(st))
	if status != 0 {
		return Reading{Note: "no_sensor"}
	}
	return fromWindowsBattery(st.BatteryPresent != 0, st.Discharging != 0, st.Rate)
}

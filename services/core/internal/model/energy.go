package model

import "time"

// Kinds of a power value. The first three stand for the whole device.
const (
	PowerWall     = "wall"
	PowerSystem   = "system"
	PowerEstimate = "estimate"
	PowerParts    = "parts"
)

// What a device was doing while it used the energy.
const (
	EnergyIdle    = "idle"
	EnergyLoad    = "load"
	EnergyJob     = "job"
	EnergyOff     = "off"
	EnergyUnknown = "unknown"
)

// PowerReading is what an agent sends.
type PowerReading struct {
	DeepIdle     *float64 `json:"deep_idle_percent,omitempty"`
	MaxMHz       float64  `json:"max_mhz,omitempty"`
	TempC        float64  `json:"cpu_temp_c,omitempty"`
	LidClosed    *bool    `json:"lid_closed,omitempty"`
	HDD          int      `json:"hdd_count,omitempty"`
	SSD          int      `json:"ssd_count,omitempty"`
	Suspended    int      `json:"suspended_disks,omitempty"`
	LinkMbps     float64  `json:"link_mbps,omitempty"`
	ActiveNvidia bool     `json:"active_nvidia,omitempty"`

	ClockMHz   float64  `json:"clock_mhz,omitempty"`
	TDP        float64  `json:"tdp_watts,omitempty"`
	Brightness *float64 `json:"brightness_percent,omitempty"`
	Display    *bool    `json:"display_on,omitempty"`
	Chassis    string   `json:"chassis,omitempty"`
	DiskMB     float64  `json:"disk_mb_s,omitempty"`
	NetworkMB  float64  `json:"network_mb_s,omitempty"`

	SystemWatts  *float64 `json:"system_watts,omitempty"`
	SystemSource string   `json:"system_source,omitempty"`
	CPUWatts     *float64 `json:"cpu_watts,omitempty"`
	CPUSource    string   `json:"cpu_source,omitempty"`
	Note         string   `json:"note,omitempty"`
	CPULocked    bool     `json:"cpu_locked,omitempty"`
}

type PowerPart struct {
	Component string  `json:"component"` // cpu | gpu | chip
	Name      string  `json:"name,omitempty"`
	Watts     float64 `json:"watts"`
}

// DevicePower is the draw right now. Without Watts, Note says why.
type EnergyFit struct {
	Weights [6]float64
	Samples int
	Error   float64
}
type Calibration struct {
	Gain, Battery float64
	Fit           [2]EnergyFit
}

type DevicePower struct {
	Uncertainty int      `json:"uncertainty_percent,omitempty"`
	Inputs      []string `json:"inputs,omitempty"`

	Watts     *float64    `json:"watts,omitempty"`
	Kind      string      `json:"kind,omitempty"`
	Source    string      `json:"source,omitempty"`
	Parts     []PowerPart `json:"parts,omitempty"`
	Note      string      `json:"note,omitempty"`
	CPULocked bool        `json:"cpu_locked,omitempty"`
}

// EnergyMeter is a meter at the socket of one device.
type EnergyMeter struct {
	Kind     string `json:"kind"` // shelly | tasmota | mystrom | homeassistant
	Address  string `json:"address"`
	Entity   string `json:"entity,omitempty"`
	HasToken bool   `json:"has_token,omitempty"`
}

type EnergySettings struct {
	IdleWatts *float64     `json:"idle_watts,omitempty"`
	MaxWatts  *float64     `json:"max_watts,omitempty"`
	Meter     *EnergyMeter `json:"meter,omitempty"`
}

type EnergyTariff struct {
	From      string  `json:"from"` // YYYY-MM-DD
	CHFPerKWh float64 `json:"chf_per_kwh"`
}

// EnergySlice is a stretch of the history with one price.
type EnergySlice struct{ From, To time.Time }

// EnergySum is what one device used in one slice, by kind and state.
type EnergySum struct {
	Uncertainty int
	Slice       int
	DeviceID    string
	Kind        string
	State       string
	WattSeconds float64
	Seconds     float64
	MinWatts    float64
	MaxWatts    float64
}

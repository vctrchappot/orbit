package metrics

import (
	"context"
	"os"
	"runtime"
	"time"
)

type FileRootCapability struct {
	ID       string `json:"id"`
	Label    string `json:"label"`
	ReadOnly bool   `json:"read_only"`
}

type Capabilities struct {
	Actions             []string `json:"actions"`
	PowerActionsEnabled bool     `json:"power_actions_enabled"`
	// ServiceControlEnabled reflects the local --allow-service-control opt-in.
	ServiceControlEnabled bool                 `json:"service_control_enabled"`
	FileRoots             []FileRootCapability `json:"file_roots,omitempty"`
	FileWriteEnabled      bool                 `json:"file_write_enabled"`
	Metrics               []string             `json:"metrics"`
	// Terminal and Tunnels reflect the local --allow-terminal and --allow-tunnels opt-ins.
	Terminal bool `json:"terminal"`
	Tunnels  bool `json:"tunnels"`
	// ScreenReady says whether screen sharing answers; only set with tunnels.
	ScreenReady *bool `json:"screen_ready,omitempty"`
	// FileStream means large files can be transferred over a stream.
	FileStream bool `json:"file_stream"`
	// WakeRelay means this agent can send magic packets for its neighbours.
	WakeRelay bool `json:"wake_relay"`
	// CI is set when this device may run GitHub Actions jobs.
	CI *CICapability `json:"ci,omitempty"`
	// Security means the agent reports the security state of its device.
	Security bool `json:"security,omitempty"`
	// SSHKeys means Orbit may keep a block of keys in this user's authorized_keys.
	SSHKeys bool `json:"ssh_keys,omitempty"`
	// Workloads means this agent may open ports of the device's workload account.
	Workloads bool `json:"workloads,omitempty"`
	// WorkloadUDP means it can do that for UDP too.
	WorkloadUDP bool `json:"workload_udp,omitempty"`
	// WorkloadReach is how far beyond the tailnet its owner lets it open them.
	WorkloadReach string `json:"workload_reach,omitempty"`
}

// CICapability is what this device grants to CI right now.
type CICapability struct {
	Runtime  string   `json:"runtime,omitempty"`
	Rootless bool     `json:"rootless"`
	Arch     string   `json:"arch"` // of the Linux containers: x64 or arm64
	CPUs     int      `json:"cpus"`
	MemoryMB int      `json:"memory_mb"`
	MaxJobs  int      `json:"max_jobs"`
	Running  []string `json:"running"`
	// Problem says why CI cannot run although it is allowed.
	Problem string `json:"problem,omitempty"`
}

type Snapshot struct {
	AgentVersion     string       `json:"agent_version"`
	Hostname         string       `json:"hostname"`
	OS               string       `json:"os"`
	OSVersion        string       `json:"os_version"`
	Arch             string       `json:"arch"`
	UptimeSeconds    *int64       `json:"uptime_seconds,omitempty"`
	BootTime         string       `json:"boot_time,omitempty"`
	CPUModel         string       `json:"cpu_model,omitempty"`
	CPUCores         *int         `json:"cpu_cores,omitempty"`
	CPUUsagePercent  *float64     `json:"cpu_usage_percent,omitempty"`
	LoadAvg1         *float64     `json:"load_avg_1,omitempty"`
	LoadAvg5         *float64     `json:"load_avg_5,omitempty"`
	LoadAvg15        *float64     `json:"load_avg_15,omitempty"`
	MemoryTotalBytes *int64       `json:"memory_total_bytes,omitempty"`
	MemoryUsedBytes  *int64       `json:"memory_used_bytes,omitempty"`
	DiskTotalBytes   *int64       `json:"disk_total_bytes,omitempty"`
	DiskUsedBytes    *int64       `json:"disk_used_bytes,omitempty"`
	BatteryPercent   *float64     `json:"battery_percent,omitempty"`
	BatteryCharging  *bool        `json:"battery_charging,omitempty"`
	OnACPower        *bool        `json:"on_ac_power,omitempty"`
	IPAddresses      []string     `json:"ip_addresses,omitempty"`
	MACAddresses     []string     `json:"mac_addresses,omitempty"`
	Interfaces       []Interface  `json:"interfaces,omitempty"`
	WakeMAC          string       `json:"wake_mac,omitempty"`
	UserIdleSeconds  *int64       `json:"user_idle_seconds,omitempty"`
	Capabilities     Capabilities `json:"capabilities"`

	// batteryKnownAbsent is set by platform collectors that can positively detect
	// the absence of a system battery. It is not serialized.
	batteryKnownAbsent bool
}

func Collect(ctx context.Context, agentVersion string, caps Capabilities) Snapshot {
	host, _ := os.Hostname()
	cores := runtime.NumCPU()
	ifaces := Interfaces(ctx)
	snap := Snapshot{
		AgentVersion: agentVersion,
		Hostname:     host,
		OS:           runtime.GOOS,
		Arch:         runtime.GOARCH,
		CPUCores:     &cores,
		IPAddresses:  orderedIPs(ifaces),
		MACAddresses: macList(ifaces),
		Interfaces:   ifaces,
		WakeMAC:      WakeMAC(ifaces),
		Capabilities: caps,
	}
	collectPlatform(ctx, &snap)
	snap.UserIdleSeconds = userIdle(ctx)
	return snap
}

// BootTime is when the device started, or zero if the system does not tell.
func BootTime(ctx context.Context) time.Time {
	var s Snapshot
	collectPlatform(ctx, &s)
	at, _ := time.Parse(time.RFC3339, s.BootTime)
	return at
}

// PlatformMetrics lists the metric families this build can genuinely collect on the
// current OS. It is advertised in capabilities so the dashboard never implies support
// for a metric (e.g. load average on Windows) that is not actually measured.
func PlatformMetrics() []string {
	return platformMetrics()
}

// FormFactor returns "laptop" when a system battery is present, "desktop" when the
// platform collector could positively determine there is none, and "" when unknown.
func (s Snapshot) FormFactor() string {
	if s.BatteryPercent != nil {
		return "laptop"
	}
	if s.batteryKnownAbsent {
		return "desktop"
	}
	return ""
}

func macList(ifaces []Interface) []string {
	var out []string
	for _, i := range Ranked(ifaces) {
		if i.MAC != "" {
			out = append(out, i.MAC)
		}
	}
	return out
}

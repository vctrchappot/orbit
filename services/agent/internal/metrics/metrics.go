package metrics

import (
	"context"
	"net"
	"os"
	"runtime"
	"sort"
	"strings"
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
	Capabilities     Capabilities `json:"capabilities"`

	// batteryKnownAbsent is set by platform collectors that can positively detect
	// the absence of a system battery. It is not serialized.
	batteryKnownAbsent bool
}

func Collect(ctx context.Context, agentVersion string, caps Capabilities) Snapshot {
	host, _ := os.Hostname()
	cores := runtime.NumCPU()
	ips, macs := collectNetwork()
	snap := Snapshot{
		AgentVersion: agentVersion,
		Hostname:     host,
		OS:           runtime.GOOS,
		Arch:         runtime.GOARCH,
		CPUCores:     &cores,
		IPAddresses:  ips,
		MACAddresses: macs,
		Capabilities: caps,
	}
	collectPlatform(ctx, &snap)
	return snap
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

func collectNetwork() (ips, macs []string) {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil, nil
	}
	ipSet := map[string]struct{}{}
	macSet := map[string]struct{}{}
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		if usableMAC(iface.HardwareAddr) {
			macSet[strings.ToUpper(iface.HardwareAddr.String())] = struct{}{}
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			ipNet, ok := a.(*net.IPNet)
			if !ok || ipNet.IP.IsLoopback() {
				continue
			}
			if ip4 := ipNet.IP.To4(); ip4 != nil {
				ipSet[ip4.String()] = struct{}{}
			}
		}
	}
	for ip := range ipSet {
		ips = append(ips, ip)
	}
	for m := range macSet {
		macs = append(macs, m)
	}
	sort.Strings(ips)
	sort.Strings(macs)
	return ips, macs
}

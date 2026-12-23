package metrics

import "strings"

// parseHardwarePorts reads `networksetup -listallhardwareports` (macOS).
func parseHardwarePorts(out string) map[string]string {
	kinds := map[string]string{}
	port := ""
	for _, line := range strings.Split(out, "\n") {
		k, v, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		v = strings.TrimSpace(v)
		switch strings.TrimSpace(k) {
		case "Hardware Port":
			port = strings.ToLower(v)
		case "Device":
			switch {
			// "Ethernet Adapter (en4)" ports are internal to Apple Silicon Macs.
			case strings.HasPrefix(port, "ethernet adapter"):
				kinds[v] = KindVirtual
			case strings.Contains(port, "wi-fi") || strings.Contains(port, "airport"):
				kinds[v] = KindWiFi
			case strings.Contains(port, "bridge") || strings.HasPrefix(port, "thunderbolt "):
				kinds[v] = KindVirtual
			case strings.Contains(port, "ethernet") || strings.Contains(port, "lan"):
				kinds[v] = KindEthernet
			}
		}
	}
	return kinds
}

// parseWomp returns the "wake on magic packet" setting from `pmset -g`.
func parseWomp(out string) string {
	for _, line := range strings.Split(out, "\n") {
		f := strings.Fields(line)
		if len(f) >= 2 && f[0] == "womp" {
			if f[1] == "1" {
				return "enabled"
			}
			return "disabled"
		}
	}
	return ""
}

// wakeArmed reports whether an adapter description appears in the output of
// `powercfg /devicequery wake_armed` (Windows).
func wakeArmed(out, description string) string {
	if strings.TrimSpace(description) == "" || strings.TrimSpace(out) == "" {
		return ""
	}
	for _, line := range strings.Split(out, "\n") {
		if strings.EqualFold(strings.TrimSpace(line), strings.TrimSpace(description)) {
			return "enabled"
		}
	}
	return "disabled"
}

// parseIfconfig returns each interface's MAC and whether its link is down.
func parseIfconfig(out string) map[string]linkInfo {
	res := map[string]linkInfo{}
	name := ""
	for _, line := range strings.Split(out, "\n") {
		if line != "" && line[0] != ' ' && line[0] != '\t' {
			name, _, _ = strings.Cut(line, ":")
			continue
		}
		li := res[name]
		switch f := strings.Fields(line); {
		case len(f) >= 2 && f[0] == "ether":
			li.mac = f[1]
		case len(f) >= 2 && f[0] == "status:":
			li.down = f[1] != "active"
		default:
			continue
		}
		res[name] = li
	}
	return res
}

// parsePortAddresses returns the burned-in MAC per device from
// `networksetup -listallhardwareports`. On Wi-Fi it is not what the network sees
// while a private address is in use, so only wired ports may rely on it.
func parsePortAddresses(out string) map[string]string {
	res := map[string]string{}
	dev := ""
	for _, line := range strings.Split(out, "\n") {
		k, v, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		switch strings.TrimSpace(k) {
		case "Device":
			dev = strings.TrimSpace(v)
		case "Ethernet Address":
			res[dev] = strings.TrimSpace(v)
		}
	}
	return res
}

// virtualDescription recognises Windows adapter descriptions of software
// adapters. "Microsoft Hyper-V Network Adapter" is deliberately not one: it is
// the real network card inside a virtual machine.
func virtualDescription(d string) bool {
	d = strings.ToLower(d)
	for _, h := range []string{"virtual", "vmware", "vpn", "tap-", "wintun", "wireguard", "tailscale", "zerotier", "bluetooth", "loopback", "wi-fi direct"} {
		if strings.Contains(d, h) {
			return true
		}
	}
	return false
}

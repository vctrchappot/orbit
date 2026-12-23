//go:build darwin

package metrics

import "context"

func platformLinks(ctx context.Context) map[string]linkInfo {
	womp := parseWomp(runCmd(ctx, "pmset", "-g"))
	out := parseIfconfig(runCmd(ctx, "ifconfig"))
	ports := runCmd(ctx, "networksetup", "-listallhardwareports")
	burned := parsePortAddresses(ports)
	for dev, kind := range parseHardwarePorts(ports) {
		li := out[dev]
		li.kind = kind
		// macOS reports 02:00:00:00:00:00 to processes it does not trust with
		// the address. The burned-in one is still right for a cable.
		if kind == KindEthernet && (li.mac == "" || li.mac == "02:00:00:00:00:00") {
			li.mac = burned[dev]
		}
		if kind == KindEthernet || kind == KindWiFi {
			li.wake = womp
		}
		out[dev] = li
	}
	return out
}

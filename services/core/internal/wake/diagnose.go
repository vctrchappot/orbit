package wake

import (
	"context"
	"strings"

	"github.com/vctr/compute-hub/services/core/internal/model"
)

// Check is one finding of the wake diagnosis. Status is ok, warn or fail.
type Check struct {
	ID     string `json:"id"`
	Status string `json:"status"`
	Title  string `json:"title"`
	Detail string `json:"detail"`
}

// Diagnose reports what Orbit can actually observe about waking dev. Firmware
// (BIOS/UEFI) settings are not visible to it, and it says so.
func (d *Dispatcher) Diagnose(ctx context.Context, dev model.Device, history []model.WakeRequest) []Check {
	var out []Check
	add := func(id, status, title, detail string) {
		out = append(out, Check{ID: id, Status: status, Title: title, Detail: detail})
	}
	mac := strings.ToUpper(strings.TrimSpace(dev.MACAddress))
	var adapter *model.NetInterface
	if dev.Metrics != nil {
		for _, i := range dev.Metrics.Interfaces {
			if mac != "" && strings.EqualFold(i.MAC, mac) {
				adapter = &i
				break
			}
		}
	}

	switch {
	case mac == "":
		add("mac", "fail", "No wake address", "Add the MAC address of the network adapter in the device settings.")
	case adapter == nil:
		add("mac", "ok", "Wake address set", mac+" (the agent did not report which adapter it belongs to)")
	case adapter.Kind == model.NetWiFi:
		add("mac", "warn", "Waking over Wi-Fi", adapter.Name+": most computers cannot be woken reliably over Wi-Fi. A cable is.")
	default:
		add("mac", "ok", "Wired adapter", adapter.Name+" "+mac)
	}
	if adapter != nil && adapter.PrivateMAC && adapter.Kind == model.NetWiFi {
		add("private_mac", "warn", "Private Wi-Fi address", "Set the private address for this network to fixed or off, otherwise the wake address goes stale.")
	}

	switch wakeSetting(dev, adapter) {
	case "enabled":
		add("os", "ok", "Wake enabled in the operating system", "")
	case "disabled":
		add("os", "fail", "Wake disabled in the operating system", osHint(dev.OS))
	default:
		add("os", "warn", "Operating system setting unknown", osHint(dev.OS))
	}

	nets := dev.Subnets()
	server := sameNet(nets, d.localNets())
	peers := d.Peers(ctx, dev)
	switch {
	case len(nets) == 0:
		add("network", "warn", "Network of the device unknown", "Update the agent to 0.7 or newer to check this.")
	case server:
		add("network", "ok", "Server is on the same network", "")
	case len(peers) > 0:
		add("network", "ok", "Another device can relay", peers[0].Name+" is on the same network and sends the packet.")
	default:
		add("network", "fail", "No sender on the device's network", "Neither the server nor an online agent shares its subnet. Magic packets do not cross routers or Tailscale.")
	}

	add("firmware", "warn", "Firmware setting cannot be checked", "Enable Wake-on-LAN in BIOS/UEFI; on many boards also disable ErP or deep sleep.")

	for _, w := range history {
		if w.Status == "reconnected" {
			add("history", "ok", "Woken successfully before", w.SentAt.Format("2006-01-02 15:04 MST"))
			return out
		}
	}
	for _, w := range history {
		if w.Status == "timed_out" {
			add("history", "warn", "Last wake did not bring it online", w.SentAt.Format("2006-01-02 15:04 MST"))
			return out
		}
	}
	add("history", "warn", "Never verified", "Send it to sleep and wake it once to prove that it works.")
	return out
}

func wakeSetting(dev model.Device, adapter *model.NetInterface) string {
	if adapter != nil {
		return adapter.Wake
	}
	return ""
}

func osHint(os string) string {
	switch os {
	case "darwin":
		return "macOS: System Settings, Battery, Options, Wake for network access. Only works from sleep, not after shutdown."
	case "windows":
		return "Windows: Device Manager, network adapter, Power Management: allow this device to wake the computer, only with a magic packet. Turn off Fast Startup to wake from shutdown."
	case "linux":
		return "Linux: check with 'sudo ethtool <adapter>' that Wake-on shows g, and set it with 'sudo ethtool -s <adapter> wol g'."
	}
	return "Enable Wake-on-LAN for the network adapter."
}

package metrics

import "testing"

func TestParseHardwarePorts(t *testing.T) {
	out := "\nHardware Port: Ethernet Adapter (en4)\nDevice: en4\nEthernet Address: 0e:00\n\nHardware Port: Thunderbolt Bridge\nDevice: bridge0\n\nHardware Port: Wi-Fi\nDevice: en0\n\nHardware Port: Thunderbolt 1\nDevice: en1\n\nHardware Port: USB 10/100/1000 LAN\nDevice: en7\n"
	got := parseHardwarePorts(out)
	for dev, want := range map[string]string{"en0": KindWiFi, "en4": KindVirtual, "en7": KindEthernet, "en1": KindVirtual, "bridge0": KindVirtual} {
		if got[dev] != want {
			t.Errorf("%s = %q want %q", dev, got[dev], want)
		}
	}
}

func TestWakeSettings(t *testing.T) {
	if parseWomp(" standby 1\n womp                 1\n") != "enabled" || parseWomp("womp 0") != "disabled" || parseWomp("") != "" {
		t.Error("parseWomp")
	}
	list := "HID Keyboard\nIntel(R) Ethernet Controller I225-V\n"
	if wakeArmed(list, "Intel(R) Ethernet Controller I225-V") != "enabled" || wakeArmed(list, "Realtek") != "disabled" || wakeArmed("", "x") != "" {
		t.Error("wakeArmed")
	}
}

func TestParseIfconfig(t *testing.T) {
	got := parseIfconfig("en0: flags=8863<UP> mtu 1500\n\tether 7a:00:00:00:00:0c\n\tstatus: active\nen4: flags=8863<UP>\n\tether 0e:00:00:00:00:0a\n\tstatus: inactive\n")
	if got["en0"].mac != "7a:00:00:00:00:0c" || got["en0"].down || !got["en4"].down {
		t.Errorf("%+v", got)
	}
}

func TestParsePortAddresses(t *testing.T) {
	got := parsePortAddresses("Hardware Port: Wi-Fi\nDevice: en0\nEthernet Address: 84:2f:57:00:00:0d\n")
	if got["en0"] != "84:2f:57:00:00:0d" {
		t.Errorf("%v", got)
	}
}

func TestVirtualDescription(t *testing.T) {
	for d, want := range map[string]bool{
		"Microsoft Hyper-V Network Adapter": false, "Intel(R) Ethernet Controller I225-V": false,
		"Hyper-V Virtual Ethernet Adapter": true, "VMware Virtual Ethernet Adapter for VMnet8": true,
		"Microsoft Wi-Fi Direct Virtual Adapter": true,
	} {
		if virtualDescription(d) != want {
			t.Errorf("%q", d)
		}
	}
}

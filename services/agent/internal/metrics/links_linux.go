//go:build linux

package metrics

import (
	"context"
	"os"
	"path/filepath"
	"strings"
)

func platformLinks(context.Context) map[string]linkInfo {
	out := map[string]linkInfo{}
	entries, err := os.ReadDir("/sys/class/net")
	if err != nil {
		return out
	}
	exists := func(p string) bool { _, err := os.Stat(p); return err == nil }
	for _, e := range entries {
		dir := filepath.Join("/sys/class/net", e.Name())
		var li linkInfo
		switch {
		case !exists(filepath.Join(dir, "device")):
			li.kind = KindVirtual
		case exists(filepath.Join(dir, "wireless")):
			li.kind = KindWiFi
		default:
			li.kind = KindEthernet
		}
		// Readable without root; ethtool's view of magic-packet mode is not.
		if b, err := os.ReadFile(filepath.Join(dir, "device", "power", "wakeup")); err == nil {
			if v := strings.TrimSpace(string(b)); v == "enabled" || v == "disabled" {
				li.wake = v
			}
		}
		out[e.Name()] = li
	}
	return out
}

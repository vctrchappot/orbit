//go:build windows

package gpu

import (
	"context"
	"encoding/binary"
	"strings"
	"time"

	"golang.org/x/sys/windows/registry"

	"github.com/vctr/compute-hub/services/agent/internal/sysexec"
)

const platformSupported = true

// Display adapter device class.
const displayClassKey = `SYSTEM\CurrentControlSet\Control\Class\{4d36e968-e325-11ce-bfc1-08002be10318}`

func collectPlatform(ctx context.Context) []GPU {
	var detailed []GPU
	if smi, ok := sysexec.FindExe("nvidia-smi"); ok {
		if out, err := sysexec.Output(ctx, 4*time.Second, smi, NvidiaQueryArgs...); err == nil {
			detailed = ParseNvidiaSMI(out)
		}
	}
	return Merge(detailed, registryAdapters())
}

// registryAdapters lists installed display adapters with their dedicated memory
// size. Live utilization for non-NVIDIA adapters is not collected in v0.3.
func registryAdapters() []GPU {
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, displayClassKey, registry.ENUMERATE_SUB_KEYS)
	if err != nil {
		return nil
	}
	defer k.Close()
	subs, err := k.ReadSubKeyNames(-1)
	if err != nil {
		return nil
	}
	out := []GPU{}
	for _, s := range subs {
		if len(s) != 4 || strings.Trim(s, "0123456789") != "" {
			continue // skip "Properties" and other non-instance keys
		}
		sk, err := registry.OpenKey(k, s, registry.QUERY_VALUE)
		if err != nil {
			continue
		}
		name, _, _ := sk.GetStringValue("DriverDesc")
		if name == "" {
			sk.Close()
			continue
		}
		g := GPU{Name: name, Vendor: VendorFromName(name), Source: "registry"}
		if mem := adapterMemory(sk); mem > 0 {
			g.MemoryTotalBytes = &mem
		}
		sk.Close()
		out = append(out, g)
	}
	return out
}

func adapterMemory(k registry.Key) int64 {
	if v, _, err := k.GetIntegerValue("HardwareInformation.qwMemorySize"); err == nil && v > 0 {
		return int64(v)
	}
	if b, _, err := k.GetBinaryValue("HardwareInformation.qwMemorySize"); err == nil && len(b) >= 8 {
		return int64(binary.LittleEndian.Uint64(b))
	}
	if v, _, err := k.GetIntegerValue("HardwareInformation.MemorySize"); err == nil && v > 0 {
		return int64(v)
	}
	if b, _, err := k.GetBinaryValue("HardwareInformation.MemorySize"); err == nil && len(b) >= 4 {
		return int64(binary.LittleEndian.Uint32(b))
	}
	return 0
}

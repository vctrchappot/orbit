// Package gpu collects per-adapter GPU telemetry without elevated privileges.
//
// Sources (each value is omitted, never guessed, when its source can't provide it):
//   - Apple Silicon: ioreg IOAccelerator PerformanceStatistics (utilization, unified memory in use)
//   - NVIDIA (Windows/Linux): nvidia-smi (utilization, VRAM, temperature, power)
//   - AMD/Intel on Linux: /sys/class/drm (amdgpu busy %, VRAM, hwmon temperature/power)
//   - Windows adapters without a vendor CLI (e.g. AMD Radeon): registry name + VRAM size only
//
// Pure parsers live in this untagged file so they are tested on every OS.
package gpu

import (
	"context"
	"encoding/csv"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

type GPU struct {
	Name               string   `json:"name"`
	Vendor             string   `json:"vendor"` // apple | nvidia | amd | intel | other
	UtilizationPercent *float64 `json:"utilization_percent,omitempty"`
	MemoryUsedBytes    *int64   `json:"memory_used_bytes,omitempty"`
	MemoryTotalBytes   *int64   `json:"memory_total_bytes,omitempty"`
	// MemoryShared marks unified memory (Apple Silicon): "used" is GPU-resident
	// system RAM and there is no separate VRAM total.
	MemoryShared bool     `json:"memory_shared,omitempty"`
	TemperatureC *float64 `json:"temperature_c,omitempty"`
	PowerWatts   *float64 `json:"power_watts,omitempty"`
	// PowerIncludesCPU marks a processor with built-in graphics, whose sensor
	// covers the whole chip.
	PowerIncludesCPU bool   `json:"power_includes_cpu,omitempty"`
	CoreCount        *int   `json:"core_count,omitempty"`
	Source           string `json:"source"` // ioreg | nvidia-smi | sysfs | registry
}

// Collect returns every physical GPU this platform can see. It never fails:
// a missing tool or permission simply yields fewer fields or adapters.
func Collect(ctx context.Context) []GPU {
	out := collectPlatform(ctx)
	if out == nil {
		return []GPU{}
	}
	return out
}

// Supported reports whether this build has any GPU collector for the OS.
func Supported() bool { return platformSupported }

func VendorFromName(name string) string {
	n := strings.ToLower(name)
	switch {
	case strings.Contains(n, "nvidia") || strings.Contains(n, "geforce") || strings.Contains(n, "quadro") || strings.Contains(n, "rtx "):
		return "nvidia"
	case strings.Contains(n, "amd") || strings.Contains(n, "radeon") || strings.Contains(n, "ati "):
		return "amd"
	case strings.Contains(n, "intel"):
		return "intel"
	case strings.Contains(n, "apple"):
		return "apple"
	}
	return "other"
}

// ---------- nvidia-smi ----------

// NvidiaQueryArgs is the fixed nvidia-smi invocation (CSV, no units).
var NvidiaQueryArgs = []string{
	"--query-gpu=name,utilization.gpu,memory.used,memory.total,temperature.gpu,power.draw",
	"--format=csv,noheader,nounits",
}

func ParseNvidiaSMI(out string) []GPU {
	r := csv.NewReader(strings.NewReader(out))
	r.TrimLeadingSpace = true
	r.FieldsPerRecord = -1
	recs, err := r.ReadAll()
	if err != nil {
		return nil
	}
	gpus := []GPU{}
	for _, rec := range recs {
		if len(rec) < 6 || strings.TrimSpace(rec[0]) == "" {
			continue
		}
		g := GPU{Name: strings.TrimSpace(rec[0]), Vendor: "nvidia", Source: "nvidia-smi"}
		g.UtilizationPercent = nvFloat(rec[1])
		if v := nvFloat(rec[2]); v != nil {
			b := int64(*v * 1024 * 1024)
			g.MemoryUsedBytes = &b
		}
		if v := nvFloat(rec[3]); v != nil {
			b := int64(*v * 1024 * 1024)
			g.MemoryTotalBytes = &b
		}
		g.TemperatureC = nvFloat(rec[4])
		g.PowerWatts = nvFloat(rec[5])
		gpus = append(gpus, g)
	}
	return gpus
}

// nvFloat parses a value, treating "[N/A]", "[Not Supported]" etc. as absent.
func nvFloat(s string) *float64 {
	s = strings.TrimSpace(s)
	if s == "" || strings.HasPrefix(s, "[") || strings.EqualFold(s, "N/A") {
		return nil
	}
	v, err := strconv.ParseFloat(s, 64)
	if err != nil || v < 0 {
		return nil
	}
	return &v
}

// ---------- ioreg (Apple Silicon) ----------

var (
	ioModelRe = regexp.MustCompile(`"model"\s*=\s*"([^"]+)"`)
	ioCoresRe = regexp.MustCompile(`"gpu-core-count"\s*=\s*(\d+)`)
	ioUtilRe  = regexp.MustCompile(`"Device Utilization %"\s*=\s*(\d+)`)
	ioMemRe   = regexp.MustCompile(`"In use system memory"\s*=\s*(\d+)`)
)

// ParseIORegAccelerators parses `ioreg -r -d 1 -w 0 -c IOAccelerator`.
func ParseIORegAccelerators(out string) []GPU {
	gpus := []GPU{}
	for _, block := range strings.Split(out, "+-o ") {
		if strings.TrimSpace(block) == "" {
			continue
		}
		m := ioModelRe.FindStringSubmatch(block)
		util := ioUtilRe.FindStringSubmatch(block)
		if m == nil && util == nil {
			continue
		}
		g := GPU{Vendor: "apple", Source: "ioreg", MemoryShared: true}
		if m != nil {
			g.Name = m[1]
			g.Vendor = VendorFromName(m[1])
			if g.Vendor == "other" {
				g.Vendor = "apple"
			}
		} else {
			g.Name = "Apple GPU"
		}
		if g.Vendor != "apple" {
			g.MemoryShared = false
		}
		if util != nil {
			if v, err := strconv.ParseFloat(util[1], 64); err == nil {
				g.UtilizationPercent = &v
			}
		}
		if mm := ioMemRe.FindStringSubmatch(block); mm != nil {
			if v, err := strconv.ParseInt(mm[1], 10, 64); err == nil {
				g.MemoryUsedBytes = &v
			}
		}
		if c := ioCoresRe.FindStringSubmatch(block); c != nil {
			if v, err := strconv.Atoi(c[1]); err == nil {
				g.CoreCount = &v
			}
		}
		gpus = append(gpus, g)
	}
	return gpus
}

// ---------- Linux DRM sysfs ----------

var cardDirRe = regexp.MustCompile(`^card\d+$`)

// ReadDRMSysfs reads GPUs under root (normally /sys/class/drm). NVIDIA cards are
// reported name-only here; nvidia-smi provides their live values when installed.
func ReadDRMSysfs(root string) []GPU {
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil
	}
	names := []string{}
	for _, e := range entries {
		if cardDirRe.MatchString(e.Name()) {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)
	gpus := []GPU{}
	for _, card := range names {
		dev := filepath.Join(root, card, "device")
		vendorID := strings.ToLower(readTrim(filepath.Join(dev, "vendor")))
		g := GPU{Source: "sysfs"}
		switch vendorID {
		case "0x1002":
			g.Vendor = "amd"
		case "0x10de":
			g.Vendor = "nvidia"
		case "0x8086":
			g.Vendor = "intel"
		case "":
			continue
		default:
			g.Vendor = "other"
		}
		g.Name = readTrim(filepath.Join(dev, "product_name"))
		if g.Name == "" {
			pci := pciID(readTrim(filepath.Join(dev, "uevent")))
			g.Name = vendorLabel(g.Vendor) + " GPU"
			if pci != "" {
				g.Name += " (" + pci + ")"
			}
		}
		if v, ok := readFloat(filepath.Join(dev, "gpu_busy_percent")); ok {
			g.UtilizationPercent = &v
		}
		if v, ok := readInt(filepath.Join(dev, "mem_info_vram_used")); ok {
			g.MemoryUsedBytes = &v
		}
		if v, ok := readInt(filepath.Join(dev, "mem_info_vram_total")); ok && v > 0 {
			g.MemoryTotalBytes = &v
		}
		if hw, _ := filepath.Glob(filepath.Join(dev, "hwmon", "hwmon*")); len(hw) > 0 {
			sort.Strings(hw)
			if v, ok := readFloat(filepath.Join(hw[0], "temp1_input")); ok {
				c := v / 1000
				g.TemperatureC = &c
			}
			for _, f := range []string{"power1_average", "power1_input"} {
				if v, ok := readFloat(filepath.Join(hw[0], f)); ok {
					w := v / 1e6
					g.PowerWatts = &w
					g.PowerIncludesCPU = isAPU(dev)
					break
				}
			}
		}
		gpus = append(gpus, g)
	}
	return gpus
}

// isAPU reads the header of amdgpu's gpu_metrics: format 1 is a graphics card,
// 2 and later are processors with built-in graphics.
func isAPU(dev string) bool {
	b, err := os.ReadFile(filepath.Join(dev, "gpu_metrics"))
	return err == nil && len(b) > 3 && b[2] >= 2
}

func pciID(uevent string) string {
	for _, line := range strings.Split(uevent, "\n") {
		if strings.HasPrefix(line, "PCI_ID=") {
			return strings.TrimPrefix(line, "PCI_ID=")
		}
	}
	return ""
}

func vendorLabel(v string) string {
	switch v {
	case "amd":
		return "AMD"
	case "nvidia":
		return "NVIDIA"
	case "intel":
		return "Intel"
	}
	return "Unknown"
}

func readTrim(p string) string {
	b, err := os.ReadFile(p)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

func readFloat(p string) (float64, bool) {
	s := readTrim(p)
	if s == "" {
		return 0, false
	}
	v, err := strconv.ParseFloat(s, 64)
	return v, err == nil
}

func readInt(p string) (int64, bool) {
	s := readTrim(p)
	if s == "" {
		return 0, false
	}
	v, err := strconv.ParseInt(s, 10, 64)
	return v, err == nil
}

// ---------- merging & filtering ----------

// virtualAdapterMarkers identifies display adapters that are not real GPUs.
var virtualAdapterMarkers = []string{
	"microsoft basic display",
	"microsoft basic render",
	"microsoft remote display",
	"microsoft hyper-v video",
	"parsec virtual",
	"virtual display",
	"indirect display",
	"iddsampledriver",
	"spacedesk",
	"meta virtual monitor",
	"citrix indirect",
	"displaylink",
}

func IsVirtualAdapter(name string) bool {
	n := strings.ToLower(name)
	for _, m := range virtualAdapterMarkers {
		if strings.Contains(n, m) {
			return true
		}
	}
	return false
}

func normName(n string) string {
	n = strings.ToLower(strings.TrimSpace(n))
	n = strings.TrimPrefix(n, "nvidia ")
	return strings.Join(strings.Fields(n), " ")
}

// Merge keeps every detailed entry and appends basic entries that are not
// already represented (same vendor and name, or same vendor when the basic
// entry is a nameless placeholder). Virtual adapters are dropped.
func Merge(detailed, basic []GPU) []GPU {
	out := []GPU{}
	for _, g := range detailed {
		if !IsVirtualAdapter(g.Name) {
			out = append(out, g)
		}
	}
	used := make([]bool, len(out))
	for _, b := range basic {
		if IsVirtualAdapter(b.Name) {
			continue
		}
		dup := false
		for i, d := range out {
			if used[i] || d.Vendor != b.Vendor {
				continue
			}
			if normName(d.Name) == normName(b.Name) || strings.HasSuffix(b.Name, " GPU") || strings.Contains(b.Name, " GPU (") {
				used[i] = true
				dup = true
				break
			}
		}
		if !dup {
			out = append(out, b)
		}
	}
	return out
}

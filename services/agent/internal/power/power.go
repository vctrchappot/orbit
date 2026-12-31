// Package power reads how much electricity this device uses, with nothing but
// the rights of an ordinary user. A value is left out, never guessed, when no
// sensor provides it.
//
// Sources:
//   - macOS notebooks: the battery controller's telemetry (ioreg), whole device
//   - Linux: the battery while it discharges or an ACPI power meter, whole device;
//     RAPL energy counters, processor only, where the owner made them readable
//   - Windows: the battery while it discharges, whole device
//
// Graphics cards are reported by package gpu. Parsers live in this untagged
// file so they are tested on every OS.
package power

import (
	"context"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Reading is one look at the sensors.
type Reading struct {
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

	// SystemWatts is what the whole device draws behind its power supply.
	SystemWatts  *float64 `json:"system_watts,omitempty"`
	SystemSource string   `json:"system_source,omitempty"` // battery | telemetry | acpi
	// CPUWatts is the processor package alone, averaged since the last reading.
	CPUWatts  *float64 `json:"cpu_watts,omitempty"`
	CPUSource string   `json:"cpu_source,omitempty"` // rapl
	// Note says why the whole device cannot be measured right now:
	// on_mains (only works on battery), no_sensor, stale.
	Note string `json:"note,omitempty"`
	// CPULocked means counters exist but only an administrator may read them.
	CPULocked bool `json:"cpu_locked,omitempty"`
}

// maxWatts rejects nonsense from a broken sensor.
const maxWatts = 5000

func (r *Reading) system(watts float64, source string) bool {
	if math.IsNaN(watts) || watts <= 0 || watts > maxWatts {
		return false
	}
	w := math.Round(watts*100) / 100
	r.SystemWatts, r.SystemSource, r.Note = &w, source, ""
	return true
}

// Meter remembers the energy counters between two readings.
type Meter struct {
	idle     counter
	idleCPUs int
	activity activity
	mu       sync.Mutex
	last     map[string]counter

	apple      appleCounter
	appleWatts float64
}

type counter struct {
	micro uint64
	at    time.Time
}

// Read never fails: a missing sensor only means fewer values.
func (m *Meter) Read(ctx context.Context) Reading {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.readPlatform(ctx, time.Now())
}

// ---------- macOS ----------

// appleCounter sums one sample of the load a second.
type appleCounter struct{ sum, count uint64 }

var (
	appleLoadRe = regexp.MustCompile(`"SystemLoad"\s*=\s*(\d+)`)
	appleSumRe  = regexp.MustCompile(`"AccumulatedSystemLoad"\s*=\s*(\d+)`)
	appleNumRe  = regexp.MustCompile(`"SystemLoadAccumulatorCount"\s*=\s*(\d+)`)
	appleTimeRe = regexp.MustCompile(`"UpdateTime"\s*=\s*(\d+)`)
)

// staleAfter is long enough for the controller, which updates about twice a minute.
const staleAfter = 3 * time.Minute

// readApple reads `ioreg -r -n AppleSmartBattery -w 0`. SystemLoad is
// the draw of the whole Mac in milliwatts, on battery and on mains, without
// what charges the battery and without the loss in the charger. That number is
// a single sample up to a minute old, so the average from the controller's
// own counter replaces it as soon as there are two counter values.
func (m *Meter) readApple(out string, now time.Time) Reading {
	r := Reading{Note: "no_sensor"}
	load := appleLoadRe.FindStringSubmatch(out)
	if load == nil {
		return r
	}
	if t := appleTimeRe.FindStringSubmatch(out); t != nil {
		if sec, err := strconv.ParseInt(t[1], 10, 64); err == nil && now.Sub(time.Unix(sec, 0)) > staleAfter {
			r.Note = "stale"
			return r
		}
	}
	mw, err := strconv.ParseFloat(load[1], 64)
	if err != nil {
		return r
	}
	c := appleCounter{number(appleSumRe, out), number(appleNumRe, out)}
	switch before := m.apple; {
	case before.count == 0 || c.count < before.count || c.sum < before.sum:
		m.appleWatts = 0 // first reading, or the controller started over
	case c.count > before.count:
		m.appleWatts = float64(c.sum-before.sum) / float64(c.count-before.count) / 1000
	}
	m.apple = c
	if m.appleWatts > 0 {
		mw = m.appleWatts * 1000
	}
	r.system(mw/1000, "telemetry")
	return r
}

func number(re *regexp.Regexp, s string) uint64 {
	if f := re.FindStringSubmatch(s); f != nil {
		if v, err := strconv.ParseUint(f[1], 10, 64); err == nil {
			return v
		}
	}
	return 0
}

// ---------- Linux ----------

func readTrim(elem ...string) string {
	b, err := os.ReadFile(filepath.Join(elem...))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

func readNumber(elem ...string) (float64, bool) {
	v, err := strconv.ParseFloat(readTrim(elem...), 64)
	return v, err == nil
}

func (m *Meter) readSysfs(root string, now time.Time) Reading {
	r := Reading{Note: "no_sensor"}
	meters, _ := filepath.Glob(filepath.Join(root, "class/hwmon/hwmon*"))
	for _, dir := range meters {
		if readTrim(dir, "name") != "power_meter" {
			continue
		}
		if uw, ok := readNumber(dir, "power1_input"); ok && r.system(uw/1e6, "acpi") {
			break
		}
		if uw, ok := readNumber(dir, "power1_average"); ok && r.system(uw/1e6, "acpi") {
			break
		}
	}
	if r.SystemWatts == nil {
		readBatteries(root, &r)
	}
	m.readRAPL(root, now, &r)
	return r
}

// readBatteries adds up the batteries of the device itself while they feed it.
func readBatteries(root string, r *Reading) {
	dirs, _ := filepath.Glob(filepath.Join(root, "class/power_supply/*"))
	total, discharging := 0.0, false
	for _, dir := range dirs {
		if readTrim(dir, "type") != "Battery" || strings.EqualFold(readTrim(dir, "scope"), "Device") {
			continue
		}
		switch readTrim(dir, "status") {
		case "Discharging":
		case "":
			continue
		default:
			if r.Note == "no_sensor" {
				r.Note = "on_mains"
			}
			continue
		}
		watts, ok := readNumber(dir, "power_now")
		watts /= 1e6
		if !ok {
			amps, okA := readNumber(dir, "current_now")
			volts, okV := readNumber(dir, "voltage_now")
			watts, ok = amps/1e6*volts/1e6, okA && okV
		}
		if !ok {
			return // a partial battery sum cannot stand for the whole device
		}
		// Some drivers report the discharge as a negative number.
		total += math.Abs(watts)
		discharging = true
	}
	if discharging {
		r.system(total, "battery")
	}
}

var raplPackageRe = regexp.MustCompile(`^package-\d+$`)

// readRAPL turns the processor's energy counters into an average power. Since
// Linux 5.10 only root may read them by default; Orbit does not change that.
func (m *Meter) readRAPL(root string, now time.Time, r *Reading) {
	zones, _ := filepath.Glob(filepath.Join(root, "class/powercap/*rapl*:*"))
	seen, total, complete := map[string]counter{}, 0.0, true
	for _, zone := range zones {
		// The memory-mapped twin counts the same energy again.
		if strings.Contains(filepath.Base(zone), "mmio") || !raplPackageRe.MatchString(readTrim(zone, "name")) {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(zone, "energy_uj"))
		if err != nil {
			complete = false
			r.CPULocked = r.CPULocked || os.IsPermission(err)
			continue
		}
		micro, err := strconv.ParseUint(strings.TrimSpace(string(raw)), 10, 64)
		if err != nil {
			complete = false
			continue
		}
		seen[zone] = counter{micro, now}
		limit, _ := readNumber(zone, "max_energy_range_uj")
		watts, ok := rate(m.last[zone], seen[zone], uint64(limit))
		total += watts
		complete = complete && ok
	}
	m.last = seen
	if len(seen) > 0 && complete && total > 0 && total <= maxWatts {
		w := math.Round(total*100) / 100
		r.CPUWatts, r.CPUSource = &w, "rapl"
	}
}

// rate is the average power between two counter values. After a long pause the
// counter may have wrapped more than once, so the pair says nothing.
func rate(a, b counter, limit uint64) (float64, bool) {
	dt := b.at.Sub(a.at)
	if a.at.IsZero() || dt < time.Second || dt > 2*time.Minute {
		return 0, false
	}
	used := b.micro - a.micro
	if b.micro < a.micro {
		if limit <= a.micro {
			return 0, false
		}
		used = limit - a.micro + b.micro
	}
	return float64(used) / 1e6 / dt.Seconds(), true
}

// ---------- Windows ----------

// fromWindowsBattery reads the rate Windows reports in milliwatts, negative
// while the battery feeds the device.
func fromWindowsBattery(present, discharging bool, rate int32) Reading {
	switch {
	case !present:
		return Reading{Note: "no_sensor"}
	case !discharging:
		return Reading{Note: "on_mains"}
	}
	r := Reading{Note: "no_sensor"}
	if rate < 0 && rate != math.MinInt32 { // the smallest number means unknown
		r.system(-float64(rate)/1000, "battery")
	}
	return r
}

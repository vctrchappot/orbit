package energy

import (
	"context"
	"math"
	"strings"
	"time"

	"github.com/vctr/compute-hub/services/core/internal/model"
)

func (t *Tracker) Enabled() bool { return t.enabled.Load() }
func (t *Tracker) Enable(ctx context.Context, on bool) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.Enabled() == on {
		return nil
	}
	if err := t.store.SetEnergyTracking(ctx, on); err != nil {
		return err
	}
	t.enabled.Store(on)
	for _, d := range t.devices {
		d.mu.Lock()
		d.at = time.Time{}
		d.auto = nil
		d.meterAt = time.Time{}
		d.mu.Unlock()
	}
	return nil
}

func fraction(v *float64) float64 {
	if v == nil {
		return 0
	}
	return max(0, min(1, *v/100))
}

// estimate models DC components in separate slots. A package measurement
// replaces its slot, including integrated graphics for a combined sensor.
func estimate(h model.HeartbeatPayload, parts []model.PowerPart) (float64, float64, []string) {
	p := h.Power
	if p == nil {
		p = &model.PowerReading{}
	}
	inputs := []string{}
	portable := h.BatteryPercent != nil || p.Chassis == "laptop"
	base, tdp := 14., 65.
	if portable {
		base, tdp = 3, 25
	}
	if h.CPUCores != nil && *h.CPUCores > 0 {
		// Logical CPUs are a weak prior when firmware does not expose a package limit.
		tdp *= min(2, max(.5, float64(*h.CPUCores)/12))
		inputs = append(inputs, "CPU count")
	}
	if strings.Contains(strings.Join(strings.Fields(h.CPUModel), " "), "i7 CPU Q 740") || strings.Contains(h.CPUModel, "i7-740QM") {
		tdp = 45
		inputs = append(inputs, "CPU TDP", "i7-740QM")
	}
	if p.TDP >= 3 && p.TDP <= 600 {
		tdp = p.TDP
		inputs = append(inputs, "CPU TDP")
	}
	if h.CPUUsagePercent != nil {
		inputs = append(inputs, "CPU load")
	}
	speed := 1.
	if p.ClockMHz > 0 {
		ref := 3000.
		if p.MaxMHz > 0 {
			ref = p.MaxMHz
		}
		speed = max(.55, min(1.35, p.ClockMHz/ref))
		inputs = append(inputs, "CPU clock")
	}
	idle := .05
	if p.DeepIdle != nil {
		idle = .08 - .06*fraction(p.DeepIdle)
		inputs = append(inputs, "deep idle")
	}
	if p.TempC > 0 {
		inputs = append(inputs, "CPU temperature")
	}
	if p.LidClosed != nil {
		inputs = append(inputs, "lid switch")
	}
	if p.LinkMbps > 0 {
		base += min(2, .3+p.LinkMbps/2000)
		inputs = append(inputs, "Ethernet link")
	}
	cpu := tdp * (idle + (1-idle)*fraction(h.CPUUsagePercent)*speed)
	gpu, measured := 0., 0.
	measuredCPU := false
	for _, part := range parts {
		if part.Component == "cpu" || part.Component == "chip" {
			cpu = part.Watts
			measured = cpu
			measuredCPU = true
			inputs = append(inputs, "CPU package")
		}
	}
	for _, g := range h.GPUs {
		if valid(g.PowerWatts) {
			if !g.PowerIncludesCPU && !(measuredCPU && g.MemoryShared) {
				gpu += *g.PowerWatts
				measured += *g.PowerWatts
			}
			inputs = append(inputs, "GPU sensor")
		} else if !g.MemoryShared {
			gpu += 7 + 140*fraction(g.UtilizationPercent)
			inputs = append(inputs, "GPU load model")
		} else if !measuredCPU {
			gpu += tdp * .35 * fraction(g.UtilizationPercent)
		}
	}
	if p.ActiveNvidia && len(h.GPUs) == 0 {
		gpu += 7
		inputs = append(inputs, "active NVIDIA (PCI, estimated)")
	}
	if h.MemoryUsedBytes != nil && h.MemoryTotalBytes != nil && *h.MemoryTotalBytes > 0 {
		base += min(1, max(0, float64(*h.MemoryUsedBytes)/float64(*h.MemoryTotalBytes)))
	}
	if h.MemoryTotalBytes != nil {
		base += min(30, max(0, float64(*h.MemoryTotalBytes)/(1<<30)*.09))
		inputs = append(inputs, "RAM")
	}
	if p.HDD+p.SSD+p.Suspended > 0 {
		base += min(30, 1.5*float64(p.HDD)+.5*float64(p.SSD)+.1*float64(p.Suspended))
		if p.HDD > 0 {
			inputs = append(inputs, "HDD")
		}
		if p.SSD > 0 {
			inputs = append(inputs, "SSD")
		}
		if p.Suspended > 0 {
			inputs = append(inputs, "suspended disk")
		}
	} else if h.DiskTotalBytes != nil {
		base += .6
		inputs = append(inputs, "disk")
	}
	if p.DiskMB > 0 {
		base += min(6, p.DiskMB*.015)
		inputs = append(inputs, "disk I/O")
	}
	if p.NetworkMB > 0 {
		base += min(5, p.NetworkMB*.025)
		inputs = append(inputs, "network I/O")
	}
	if p.Display != nil {
		inputs = append(inputs, "display state")
	}
	if p.Brightness != nil {
		inputs = append(inputs, "brightness")
	}
	if portable && (p.Display == nil || *p.Display) && (p.LidClosed == nil || !*p.LidClosed) {
		screen := 3.
		if p.Brightness != nil {
			screen = 1 + 6*fraction(p.Brightness)
		}
		base += screen
	}
	return (base + cpu + gpu - measured) / .90, measured / .90, inputs
}

func (t *Tracker) automatic(ctx context.Context, id string, d *device, h model.HeartbeatPayload, out *model.DevicePower, wall bool) {
	raw, measured, inputs := estimate(h, out.Parts)
	out.Inputs = inputs
	if out.Kind == model.PowerSystem {
		out.Inputs = append(out.Inputs, "system sensor", out.Source)
	}
	if h.Power != nil && valid(h.Power.CPUWatts) && (h.Power.CPUSource == "rapl" || h.Power.CPUSource == "LibreHardwareMonitor") {
		out.Inputs = append(out.Inputs, h.Power.CPUSource)
	}
	if h.BatteryPercent != nil {
		out.Inputs = append(out.Inputs, "battery")
	}
	if h.Power != nil && (h.Power.Chassis == "laptop" || h.Power.Chassis == "desktop") {
		out.Inputs = append(out.Inputs, h.Power.Chassis)
	}
	if !d.loaded {
		c, err := t.store.Calibration(ctx, id)
		if err == nil {
			d.cal = c
			d.loaded = true
		}
	}
	battery := h.OnACPower != nil && !*h.OnACPower || out.Source == "battery"
	if battery {
		raw *= .85
	}
	x := features(h)
	fit := &d.cal.Fit[0]
	gain := &d.cal.Gain
	if battery {
		gain = &d.cal.Battery
		fit = &d.cal.Fit[1]
	}
	if out.Kind == model.PowerSystem {
		if battery {
			out.Uncertainty = 20
			w := *out.Watts / .90
			out.Watts = &w
			out.Source = "battery"
		}
	}
	d.signal = measured + raw
	if out.Kind == model.PowerSystem {
		d.signal = *out.Watts
	}
	if wall || (battery && out.Kind == model.PowerSystem) {
		target := d.meterWatts
		if !wall {
			target = *out.Watts
		}
		// Calibrate only the unmeasured remainder. Sensors stay in physical units.
		target -= measured
		// Do not learn charger spikes, standby, or repeated meter samples.
		if d.loaded && (!wall || d.meterAt.After(d.learned)) && (!wall || !battery) && (h.BatteryCharging == nil || !*h.BatteryCharging) && target >= raw*.25 && target <= raw*4 {
			if *gain == 0 {
				*gain = 1
			}
			learn(fit, x, target/raw, *gain)
			*gain += .1 * (target/raw - *gain)
			d.learned = t.now()
			if d.learned.Sub(d.saved) > 5*time.Minute {
				if err := t.store.SaveCalibration(ctx, id, d.cal); err == nil {
					d.saved = d.learned
				} else {
					t.logger.Warn("energy calibration not saved", "error", err)
				}
			}
		}
	}
	if wall || out.Kind == model.PowerSystem {
		return
	}
	if h.CPUUsagePercent == nil && len(out.Parts) == 0 && h.CPUCores == nil {
		d.signal = 0
		return
	}
	if out.Source == "load" && len(out.Parts) == 0 {
		return
	}
	out.Source, out.Uncertainty = "hardware", 60
	if len(out.Parts) > 0 {
		out.Source, out.Uncertainty = "components", 35
	}
	scale := *gain
	if fit.Samples > 0 {
		scale = predict(fit, x)
		if fit.Samples >= 30 {
			floor := 35
			if len(out.Parts) > 0 {
				floor = 25
			}
			out.Uncertainty = max(floor, min(100, int(math.Ceil(200*fit.Error))+15))
		}
	}
	if scale == 0 && battery {
		scale = d.cal.Gain
	}
	if scale == 0 && !battery {
		scale = d.cal.Battery
	}
	if scale > 0 {
		raw *= scale
		out.Inputs = append(out.Inputs, "calibration")
	}
	raw += measured
	if raw > maxWatts || math.IsNaN(raw) {
		out.Watts = nil
		out.Kind = ""
		out.Source = ""
		out.Uncertainty = 0
		out.Note = "no_sensor"
		return
	}
	w := math.Round(raw*10) / 10
	out.Watts, out.Kind, out.Note = &w, model.PowerEstimate, ""
}

// Normalized online regression predicts the ratio between the reference
// remainder and the prior. Separate fits avoid transferring battery throttling.
func features(h model.HeartbeatPayload) [6]float64 {
	x := [6]float64{1, fraction(h.CPUUsagePercent)}
	if p := h.Power; p != nil {
		x[2] = min(1, max(0, p.DiskMB/100))
		x[3] = min(1, max(0, p.NetworkMB/100))
		x[4] = fraction(p.DeepIdle)
		x[5] = min(1, max(0, (p.TempC-35)/50))
	}
	return x
}
func predict(f *model.EnergyFit, x [6]float64) float64 {
	y := 0.
	for i, v := range x {
		y += v * f.Weights[i]
	}
	return min(4, max(.25, y))
}
func learn(f *model.EnergyFit, x [6]float64, target, prior float64) {
	if f.Samples == 0 {
		f.Weights[0] = prior
	}
	delta := target - predict(f, x)
	norm := 0.
	for _, v := range x {
		norm += v * v
	}
	for i, v := range x {
		f.Weights[i] += .1 * delta * v / norm
	}
	f.Samples++
	f.Error += (math.Abs(delta)/target - f.Error) / float64(min(30, f.Samples))
}

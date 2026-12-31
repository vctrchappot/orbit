// Package energy turns power readings into energy. For each device it picks
// the best source there is, keeps measured, estimated and partial values
// apart, and books only time that a source really covered.
package energy

import (
	"context"
	"encoding/json"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"github.com/vctr/compute-hub/services/core/internal/model"
)

const (
	// maxGap is the longest pause two samples may bridge. Longer ones stay empty.
	maxGap = 2 * time.Minute
	// meterFresh is how long a meter's value stands for now.
	meterFresh = time.Minute
	pollEvery  = 15 * time.Second
	maxWatts   = 5000
	// idleBelow is the load of processor and graphics that still counts as idle.
	idleBelow = 10
)

// Store is what the tracker needs from the database.
type Store interface {
	AddEnergy(ctx context.Context, deviceID, kind, state string, from, to time.Time, watts float64, uncertainty int) error
	EnergyTracking(context.Context) (bool, error)
	SetEnergyTracking(context.Context, bool) error
	Calibration(context.Context, string) (model.Calibration, error)
	SaveCalibration(context.Context, string, model.Calibration) error
	EnergySettings(ctx context.Context) (map[string]model.EnergySettings, error)
	SetEnergySettings(ctx context.Context, deviceID string, set model.EnergySettings) error
	WorkflowRunningOn(ctx context.Context, deviceID string) (bool, error)
}

type Tracker struct {
	enabled atomic.Bool
	store   Store
	logger  *slog.Logger
	secret  string        // file with the meters' tokens
	online  time.Duration // how long a heartbeat proves that a device runs
	now     func() time.Time
	read    func(ctx context.Context, m model.EnergyMeter, token string) (float64, error)
	wake    chan struct{} // asks the meters now instead of at the next tick

	mu       sync.Mutex
	settings map[string]model.EnergySettings
	tokens   map[string]string
	devices  map[string]*device
}

type device struct {
	cal            model.Calibration
	loaded         bool
	learned, saved time.Time
	signal         float64
	auto           *model.EnergyMeter
	uncertainty    int
	source         string
	mu             sync.Mutex // orders the samples of one device
	// The sample that energy is booked from.
	at    time.Time
	watts float64
	kind  string

	state   string
	stateAt time.Time

	meterAt    time.Time
	meterWatts float64
	meterErr   string
}

func New(st Store, dir string, online time.Duration, logger *slog.Logger) *Tracker {
	return &Tracker{store: st, logger: logger, secret: filepath.Join(dir, "energy-meters.json"), online: online, now: time.Now, read: ReadMeter, wake: make(chan struct{}, 1),
		settings: map[string]model.EnergySettings{}, tokens: map[string]string{}, devices: map[string]*device{}}
}

// Load reads the settings once at the start.
func (t *Tracker) Load(ctx context.Context) error {
	on, err := t.store.EnergyTracking(ctx)
	if err != nil {
		return err
	}
	t.enabled.Store(on)
	set, err := t.store.EnergySettings(ctx)
	if err != nil {
		return err
	}
	tokens := map[string]string{}
	if b, err := os.ReadFile(t.secret); err == nil {
		_ = json.Unmarshal(b, &tokens)
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.settings, t.tokens = set, tokens
	return nil
}

func (t *Tracker) device(id string) (*device, model.EnergySettings) {
	t.mu.Lock()
	defer t.mu.Unlock()
	d := t.devices[id]
	if d == nil {
		d = &device{}
		t.devices[id] = d
	}
	return d, t.settings[id]
}

// Heartbeat books the time since the last sample and returns the draw now.
func (t *Tracker) Heartbeat(ctx context.Context, id string, hb model.HeartbeatPayload) *model.DevicePower {
	d, set := t.device(id)
	working := hb.Capabilities.CI != nil && len(hb.Capabilities.CI.Running) > 0
	if !working {
		working, _ = t.store.WorkflowRunningOn(ctx, id)
	}
	now := t.now()
	d.mu.Lock()
	defer d.mu.Unlock()
	d.state, d.stateAt = state(hb, working), now
	draw := Draw(hb, set)
	if set.Meter == nil && t.Enabled() {
		set.Meter = d.auto
	}
	wall := set.Meter != nil && now.Sub(d.meterAt) <= meterFresh
	if t.Enabled() {
		t.automatic(ctx, id, d, hb, draw, wall)
	}
	if wall {
		draw.Uncertainty = 5
		// The poll of the meter books the energy.
		w := d.meterWatts
		draw.Watts, draw.Kind, draw.Source, draw.Note = &w, model.PowerWall, set.Meter.Kind, ""
		return draw
	}
	if draw.Watts == nil {
		d.at = time.Time{}
		return draw
	}
	t.book(ctx, id, d, now, *draw.Watts, draw.Kind, draw.Uncertainty, draw.Source)
	return draw
}

func (t *Tracker) book(ctx context.Context, id string, d *device, now time.Time, watts float64, kind string, uncertainty int, source string) {
	previous := d.uncertainty
	d.uncertainty, d.source = uncertainty, source
	from, average := d.at, watts
	if d.kind == kind {
		average = (d.watts + watts) / 2
		uncertainty = max(previous, uncertainty)
	}
	d.at, d.watts, d.kind = now, watts, kind
	if from.IsZero() || !now.After(from) || now.Sub(from) > maxGap {
		return
	}
	if err := t.store.AddEnergy(ctx, id, kind, d.state, from, now, average, uncertainty); err != nil {
		t.logger.Warn("energy was not recorded", "device_id", id, "error", err)
	}
}

func state(hb model.HeartbeatPayload, working bool) string {
	if working {
		return model.EnergyJob
	}
	if hb.CPUUsagePercent == nil {
		return model.EnergyUnknown
	}
	if *hb.CPUUsagePercent >= idleBelow {
		return model.EnergyLoad
	}
	for _, g := range hb.GPUs {
		if g.UtilizationPercent != nil && *g.UtilizationPercent >= idleBelow {
			return model.EnergyLoad
		}
	}
	return model.EnergyIdle
}

func valid(w *float64) bool { return w != nil && *w >= 0 && *w <= maxWatts && !math.IsNaN(*w) }

// Draw picks the best value in a heartbeat: a sensor for the whole device, then
// the owner's estimate, then the parts that measure themselves.
func Draw(hb model.HeartbeatPayload, set model.EnergySettings) *model.DevicePower {
	out := &model.DevicePower{Note: "agent_old"}
	p := hb.Power
	if p != nil {
		out.Note, out.CPULocked = "no_sensor", p.CPULocked
		if p.Note == "on_mains" || p.Note == "stale" {
			out.Note = p.Note
		}
	}
	chip := false
	for _, g := range hb.GPUs {
		if !valid(g.PowerWatts) || len(out.Parts) >= 8 {
			continue
		}
		part := model.PowerPart{Component: "gpu", Name: g.Name, Watts: *g.PowerWatts}
		if g.PowerIncludesCPU {
			part.Component, chip = "chip", true
		}
		out.Parts = append(out.Parts, part)
	}
	if p != nil && valid(p.CPUWatts) && !chip { // the chip's sensor counted it already
		out.Parts = append([]model.PowerPart{{Component: "cpu", Name: hb.CPUModel, Watts: *p.CPUWatts}}, out.Parts...)
	}
	use := func(watts float64, kind, source string) *model.DevicePower {
		out.Uncertainty = map[string]int{model.PowerSystem: 15, model.PowerEstimate: 60, model.PowerParts: 20}[kind]
		out.Watts, out.Kind, out.Source, out.Note = &watts, kind, source, ""
		return out
	}
	if p != nil && valid(p.SystemWatts) && *p.SystemWatts > 0 {
		source := "sensor"
		if p.SystemSource == "battery" || p.SystemSource == "telemetry" || p.SystemSource == "acpi" {
			source = p.SystemSource
		}
		return use(*p.SystemWatts, model.PowerSystem, source)
	}
	if set.IdleWatts != nil && set.MaxWatts != nil && hb.CPUUsagePercent != nil {
		note := out.Note
		load := min(max(*hb.CPUUsagePercent, 0), 100) / 100
		use(math.Round((*set.IdleWatts+(*set.MaxWatts-*set.IdleWatts)*load)*10)/10, model.PowerEstimate, "load")
		out.Note = note // why it is only an estimate
		return out
	}
	if len(out.Parts) > 0 {
		sum, note := 0.0, out.Note
		for _, part := range out.Parts {
			sum += part.Watts
		}
		use(sum, model.PowerParts, "sensor")
		out.Note = note
	}
	return out
}

// Live is the last sample, if it still stands for now.
type Live struct {
	Uncertainty int
	Source      string
	Watts       float64
	Kind        string
}

func (t *Tracker) Now(id string) *Live {
	d, _ := t.device(id)
	d.mu.Lock()
	defer d.mu.Unlock()
	age := t.now().Sub(d.at)
	if d.kind == "" || age > maxGap || (d.kind == model.PowerWall && age > meterFresh) || (d.kind != model.PowerWall && age > t.online) {
		return nil
	}
	return &Live{d.uncertainty, d.source, d.watts, d.kind}
}

// Forget drops what is kept in memory for a deleted device.
func (t *Tracker) Forget(id string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	delete(t.devices, id)
	delete(t.settings, id)
	if _, ok := t.tokens[id]; ok {
		delete(t.tokens, id)
		_ = t.saveTokens()
	}
}

// ---------- meters ----------

// Run polls the meters until ctx ends. A meter also counts while its device is
// off, which is the only way to see standby.
func (t *Tracker) Run(ctx context.Context) {
	go t.discover(ctx)
	tick := time.NewTicker(pollEvery)
	defer tick.Stop()
	for {
		t.poll(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.wake:
		case <-tick.C:
		}
	}
}

func (t *Tracker) poll(ctx context.Context) {
	type target struct {
		id    string
		meter model.EnergyMeter
		token string
	}
	t.mu.Lock()
	targets := []target{}
	for id, set := range t.settings {
		if set.Meter != nil {
			targets = append(targets, target{id, *set.Meter, t.tokens[id]})
		}
	}
	t.mu.Unlock()
	var wg sync.WaitGroup
	slots := make(chan struct{}, 8)
	for _, m := range targets {
		wg.Add(1)
		slots <- struct{}{}
		go func() {
			defer func() { <-slots; wg.Done() }()
			watts, err := t.read(ctx, m.meter, m.token)
			if ctx.Err() != nil {
				return
			}
			t.meterSample(ctx, m.id, m.meter, watts, err)
		}()
	}
	wg.Wait()
}

func (t *Tracker) meterSample(ctx context.Context, id string, m model.EnergyMeter, watts float64, err error) {
	d, set := t.device(id)
	if set.Meter == nil || *set.Meter != m {
		return // changed while the answer was on its way
	}
	now := t.now()
	d.mu.Lock()
	defer d.mu.Unlock()
	if err != nil {
		if d.meterErr == "" {
			t.logger.Warn("power meter does not answer", "device_id", id, "kind", m.Kind, "error", err)
		}
		d.meterErr = err.Error()
		return
	}
	d.meterErr, d.meterAt, d.meterWatts = "", now, watts
	if now.Sub(d.stateAt) > t.online {
		d.state = model.EnergyOff
	}
	t.book(ctx, id, d, now, watts, model.PowerWall, 5, m.Kind)
}

// MeterError is why the meter gave no value the last time.
func (t *Tracker) MeterError(id string) string {
	d, _ := t.device(id)
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.meterErr
}

// ---------- settings ----------

func (t *Tracker) Settings(id string) model.EnergySettings {
	t.mu.Lock()
	defer t.mu.Unlock()
	set := t.settings[id]
	if set.Meter != nil {
		m := *set.Meter
		m.HasToken = t.tokens[id] != ""
		set.Meter = &m
	}
	return set
}

// Token returns the token to use with m: a new one, or the stored one if it was
// given for the same place. It never goes anywhere else.
func (t *Tracker) Token(id string, m model.EnergyMeter, given string) string {
	if given != "" {
		return given
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if old := t.settings[id].Meter; old != nil && old.Kind == m.Kind && old.Address == m.Address {
		return t.tokens[id]
	}
	return ""
}

// SharedWith names another device that already uses this meter.
func (t *Tracker) SharedWith(id string, m model.EnergyMeter) string {
	t.mu.Lock()
	defer t.mu.Unlock()
	for other, set := range t.settings {
		if other != id && set.Meter != nil && set.Meter.Address == m.Address && set.Meter.Entity == m.Entity {
			return other
		}
	}
	return ""
}

func (t *Tracker) Save(ctx context.Context, id string, set model.EnergySettings, token string) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if set.Meter != nil {
		m := *set.Meter
		m.HasToken = false
		set.Meter = &m
	}
	if set.Meter == nil || token == "" {
		delete(t.tokens, id)
	} else {
		t.tokens[id] = token
	}
	if err := t.saveTokens(); err != nil {
		return err
	}
	if err := t.store.SetEnergySettings(ctx, id, set); err != nil {
		return err
	}
	old := t.settings[id].Meter
	t.settings[id] = set
	if d := t.devices[id]; d != nil && (old == nil || set.Meter == nil || *old != *set.Meter) {
		d.mu.Lock()
		d.auto = nil
		d.meterAt, d.meterWatts, d.meterErr = time.Time{}, 0, ""
		d.mu.Unlock()
	}
	select {
	case t.wake <- struct{}{}: // a new meter shows its value at once
	default:
	}
	return nil
}

func (t *Tracker) saveTokens() error {
	if len(t.tokens) == 0 {
		if err := os.Remove(t.secret); err != nil && !os.IsNotExist(err) {
			return err
		}
		return nil
	}
	b, err := json.Marshal(t.tokens)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(t.secret), 0o700); err != nil {
		return err
	}
	tmp := t.secret + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, t.secret)
}

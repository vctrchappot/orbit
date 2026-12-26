package store

import (
	"context"
	"database/sql"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/vctr/compute-hub/services/core/internal/model"
)

// KnownServiceIDs are the adapters the control plane understands. Anything
// else an agent reports is dropped rather than rendered.
var KnownServiceIDs = []string{
	"app", "docker", "sshd", "sunshine", "ollama",
	"plex", "jellyfin", "immich", "homeassistant", "syncthing", "uptimekuma", "grafana", "portainer", "postgres", "redis", SystemUnits,
}

// SystemUnits is the service that lists what a device's own system keeps running.
const SystemUnits = "system"

var (
	knownServiceStatus = []string{"running", "stopped", "not_installed", "unknown"}
	knownControls      = []string{"start", "stop", "restart", "unload_model"}
	knownUnitStates    = []string{"running", "stopped", "failed"}
	unitIDRe           = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9:_.\\@-]{0,119}\.service$`)
	containerIDRe      = regexp.MustCompile(`^[a-f0-9]{12,64}$`)
)

const (
	maxGPUs       = 8
	maxContainers = 50
	maxModels     = 20
	maxUnits      = 80
	maxUnitPorts  = 8
)

func clip(s string, n int) string {
	s = strings.TrimSpace(s)
	if len(s) > n {
		return s[:n]
	}
	return s
}

func validPct(v *float64) *float64 {
	if v == nil || *v < 0 || *v > 100 {
		return nil
	}
	return v
}

func nonNegI(v *int64) *int64 {
	if v == nil || *v < 0 {
		return nil
	}
	return v
}

// SanitizeGPUs bounds and cleans agent-reported GPU data.
func SanitizeGPUs(in []model.GPU) []model.GPU {
	out := []model.GPU{}
	for _, g := range in {
		if len(out) >= maxGPUs {
			break
		}
		g.Name = clip(g.Name, 120)
		if g.Name == "" {
			continue
		}
		g.Vendor = clip(g.Vendor, 16)
		g.Source = clip(g.Source, 24)
		g.UtilizationPercent = validPct(g.UtilizationPercent)
		g.MemoryUsedBytes = nonNegI(g.MemoryUsedBytes)
		g.MemoryTotalBytes = nonNegI(g.MemoryTotalBytes)
		if g.TemperatureC != nil && (*g.TemperatureC < -50 || *g.TemperatureC > 150) {
			g.TemperatureC = nil
		}
		if g.PowerWatts != nil && (*g.PowerWatts < 0 || *g.PowerWatts > 2000) {
			g.PowerWatts = nil
		}
		out = append(out, g)
	}
	return out
}

// SanitizeServices keeps only known adapters, known statuses and controls, and
// well-formed container IDs, truncating free text.
func SanitizeServices(in []model.Service) []model.Service {
	out := []model.Service{}
	seen := map[string]bool{}
	for _, s := range in {
		if !slices.Contains(KnownServiceIDs, s.ID) || seen[s.ID] {
			continue
		}
		seen[s.ID] = true
		if !slices.Contains(knownServiceStatus, s.Status) {
			s.Status = "unknown"
		}
		s.Name = clip(s.Name, 60)
		s.Version = clip(s.Version, 60)
		s.Detail = clip(s.Detail, 240)
		s.Endpoint = clip(s.Endpoint, 80)
		s.Manager = clip(s.Manager, 24)
		s.ControlNote = clip(s.ControlNote, 240)
		ctls := []string{}
		for _, c := range s.Controls {
			if slices.Contains(knownControls, c) && !slices.Contains(ctls, c) {
				ctls = append(ctls, c)
			}
		}
		s.Controls = ctls
		models := []model.OllamaModel{}
		for _, m := range s.Models {
			if len(models) >= maxModels {
				break
			}
			m.Name = clip(m.Name, 200)
			m.ExpiresAt = clip(m.ExpiresAt, 40)
			if m.Name != "" {
				models = append(models, m)
			}
		}
		s.Models = models
		containers := []model.Container{}
		for _, c := range s.Containers {
			if len(containers) >= maxContainers {
				break
			}
			if !containerIDRe.MatchString(c.ID) {
				continue
			}
			c.Name = clip(c.Name, 120)
			c.Image = clip(c.Image, 200)
			c.State = clip(c.State, 24)
			c.Status = clip(c.Status, 120)
			containers = append(containers, c)
		}
		s.Containers = containers
		apps := []model.AppState{}
		for _, a := range s.Apps {
			if len(apps) >= 40 || a.ID == "" || len(a.ID) > 40 || (a.Kind != "app" && a.Kind != "unit") || !slices.Contains(knownServiceStatus, a.State) {
				continue
			}
			a.Name = clip(a.Name, 60)
			apps = append(apps, a)
		}
		s.Apps = apps
		s.Units = sanitizeUnits(s.Units)
		out = append(out, s)
	}
	return out
}

func sanitizeUnits(in []model.Unit) []model.Unit {
	out := []model.Unit{}
	for _, u := range in {
		if len(out) >= maxUnits || !unitIDRe.MatchString(u.ID) || !slices.Contains(knownUnitStates, u.State) {
			continue
		}
		if slices.ContainsFunc(out, func(o model.Unit) bool { return o.ID == u.ID && o.User == u.User }) {
			continue
		}
		u.Name = clip(u.Name, 120)
		if u.Name == "" {
			u.Name = strings.TrimSuffix(u.ID, ".service")
		}
		if _, err := time.Parse(time.RFC3339, u.Since); err != nil {
			u.Since = ""
		}
		u.MemoryBytes = max(u.MemoryBytes, 0)
		ports := []model.UnitPort{}
		for _, p := range u.Ports {
			if len(ports) < maxUnitPorts && p.Port > 0 && p.Port <= 65535 {
				p.Title = clip(p.Title, 240)
				ports = append(ports, p)
			}
		}
		u.Ports = ports
		out = append(out, u)
	}
	return out
}

// UnitTarget names a unit in a watch: those of the agent's own account may have
// the same name as one of the system.
func UnitTarget(u model.Unit) string {
	if u.User {
		return "user/" + u.ID
	}
	return u.ID
}

// GPUAggregate reduces several adapters to one history sample: the busiest
// GPU's utilization, total GPU memory in use, and the hottest temperature.
func GPUAggregate(gpus []model.GPU) (usage *float64, memUsed *int64, temp *float64) {
	for _, g := range gpus {
		if g.UtilizationPercent != nil && (usage == nil || *g.UtilizationPercent > *usage) {
			v := *g.UtilizationPercent
			usage = &v
		}
		if g.MemoryUsedBytes != nil {
			if memUsed == nil {
				memUsed = new(int64)
			}
			*memUsed += *g.MemoryUsedBytes
		}
		if g.TemperatureC != nil && (temp == nil || *g.TemperatureC > *temp) {
			v := *g.TemperatureC
			temp = &v
		}
	}
	return usage, memUsed, temp
}

// FindService returns the latest reported state of one adapter.
func FindService(d model.Device, id string) (model.Service, bool) {
	for _, s := range d.Services {
		if s.ID == id {
			return s, true
		}
	}
	return model.Service{}, false
}

// ---------- history & retention ----------

// HistoryRanges maps an allowed range to its bucket width (≈120 points each).
var HistoryRanges = map[string]struct{ Span, Bucket time.Duration }{
	"1h":  {time.Hour, 30 * time.Second},
	"6h":  {6 * time.Hour, 3 * time.Minute},
	"24h": {24 * time.Hour, 12 * time.Minute},
	"7d":  {7 * 24 * time.Hour, 84 * time.Minute},
}

type bucketAcc struct {
	n                                 int
	cpuSum, memSum, gpuSum, gmemSum   float64
	cpuN, memN, gpuN, gmemN           int
	cpuMax, gpuMax, gtempMax, battSum float64
	hasCPUMax, hasGPUMax, hasGT       bool
	battN                             int
	memTotal, diskUsed, diskTotal     *int64
}

// MetricHistory downsamples heartbeats since `since` into fixed buckets.
// Buckets without samples are omitted so gaps (device offline) stay visible.
func (s *Store) MetricHistory(ctx context.Context, deviceID string, since time.Time, bucket time.Duration) ([]model.MetricBucket, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT recorded_at, cpu_usage_percent, memory_used_bytes, memory_total_bytes,
		       disk_used_bytes, disk_total_bytes, battery_percent,
		       gpu_usage_percent, gpu_memory_used_bytes, gpu_temperature_c
		FROM device_metrics WHERE device_id = ? AND recorded_at >= ?
		ORDER BY recorded_at ASC
	`, deviceID, formatTime(since))
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	order := []int64{}
	accs := map[int64]*bucketAcc{}
	bsec := int64(bucket / time.Second)
	if bsec <= 0 {
		bsec = 60
	}
	for rows.Next() {
		var recAt string
		var cpu, batt, gpu, gtemp sql.NullFloat64
		var memU, memT, diskU, diskT, gmem sql.NullInt64
		if err := rows.Scan(&recAt, &cpu, &memU, &memT, &diskU, &diskT, &batt, &gpu, &gmem, &gtemp); err != nil {
			return nil, err
		}
		t := parseTime(recAt)
		key := t.Unix() / bsec * bsec
		a, ok := accs[key]
		if !ok {
			a = &bucketAcc{}
			accs[key] = a
			order = append(order, key)
		}
		a.n++
		if cpu.Valid {
			a.cpuSum += cpu.Float64
			a.cpuN++
			if !a.hasCPUMax || cpu.Float64 > a.cpuMax {
				a.cpuMax, a.hasCPUMax = cpu.Float64, true
			}
		}
		if memU.Valid {
			a.memSum += float64(memU.Int64)
			a.memN++
		}
		if memT.Valid {
			v := memT.Int64
			a.memTotal = &v
		}
		if diskU.Valid {
			v := diskU.Int64
			a.diskUsed = &v
		}
		if diskT.Valid {
			v := diskT.Int64
			a.diskTotal = &v
		}
		if batt.Valid {
			a.battSum += batt.Float64
			a.battN++
		}
		if gpu.Valid {
			a.gpuSum += gpu.Float64
			a.gpuN++
			if !a.hasGPUMax || gpu.Float64 > a.gpuMax {
				a.gpuMax, a.hasGPUMax = gpu.Float64, true
			}
		}
		if gmem.Valid {
			a.gmemSum += float64(gmem.Int64)
			a.gmemN++
		}
		if gtemp.Valid && (!a.hasGT || gtemp.Float64 > a.gtempMax) {
			a.gtempMax, a.hasGT = gtemp.Float64, true
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	avg := func(sum float64, n int) *float64 {
		if n == 0 {
			return nil
		}
		v := sum / float64(n)
		return &v
	}
	ptr := func(v float64, ok bool) *float64 {
		if !ok {
			return nil
		}
		return &v
	}
	out := make([]model.MetricBucket, 0, len(order))
	for _, k := range order {
		a := accs[k]
		out = append(out, model.MetricBucket{
			Start:             time.Unix(k, 0).UTC(),
			Samples:           a.n,
			CPUAvg:            avg(a.cpuSum, a.cpuN),
			CPUMax:            ptr(a.cpuMax, a.hasCPUMax),
			MemoryUsedAvg:     avg(a.memSum, a.memN),
			MemoryTotal:       a.memTotal,
			GPUAvg:            avg(a.gpuSum, a.gpuN),
			GPUMax:            ptr(a.gpuMax, a.hasGPUMax),
			GPUMemoryUsedAvg:  avg(a.gmemSum, a.gmemN),
			GPUTemperatureMax: ptr(a.gtempMax, a.hasGT),
			DiskUsed:          a.diskUsed,
			DiskTotal:         a.diskTotal,
			BatteryAvg:        avg(a.battSum, a.battN),
		})
	}
	return out, nil
}

// PruneMetrics deletes metric samples recorded before cutoff.
func (s *Store) PruneMetrics(ctx context.Context, cutoff time.Time) (int64, error) {
	res, err := s.db.ExecContext(ctx, `DELETE FROM device_metrics WHERE recorded_at < ?`, formatTime(cutoff))
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// CompleteAgentAction records an agent-reported result. It only touches an
// action that belongs to deviceID and is still in flight, so an agent can
// neither complete another device's action nor rewrite a finished one.
func (s *Store) CompleteAgentAction(ctx context.Context, deviceID, id, status, message string, durationMs *int64) (model.DeviceAction, error) {
	var dur any
	if durationMs != nil {
		dur = *durationMs
	}
	res, err := s.db.ExecContext(ctx, `
		UPDATE device_actions SET status = ?, message = ?, duration_ms = ?, completed_at = ?
		WHERE id = ? AND device_id = ? AND status IN ('queued', 'dispatched')
	`, status, clip(message, 500), dur, formatTime(time.Now().UTC()), id, deviceID)
	if err != nil {
		return model.DeviceAction{}, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return model.DeviceAction{}, ErrNotFound
	}
	return s.GetDeviceAction(ctx, id)
}

// ServiceState says whether a service, container or app runs, and whether that is
// known at all.
func ServiceState(dev model.Device, service, target string) (running, known bool) {
	svc, ok := FindService(dev, service)
	if !ok {
		return false, false
	}
	switch service {
	case "docker":
		if svc.Status != "running" {
			return false, false // the engine is down; starting a container cannot work
		}
		for _, c := range svc.Containers {
			if c.ID == target {
				return c.State == "running", true
			}
		}
		return false, false
	case "app":
		for _, a := range svc.Apps {
			if a.ID == target {
				return a.State == "running", a.State == "running" || a.State == "stopped"
			}
		}
		return false, false
	case SystemUnits:
		for _, u := range svc.Units {
			if UnitTarget(u) == target {
				return u.State == "running", true
			}
		}
		// The device names what runs, so a service that is missing does not. Only
		// a list that is cut off, or has nothing of that account, says nothing.
		user := strings.HasPrefix(target, "user/")
		complete := len(svc.Units) < maxUnits && slices.ContainsFunc(svc.Units, func(u model.Unit) bool { return u.User == user })
		return false, complete
	}
	return svc.Status == "running", svc.Status == "running" || svc.Status == "stopped"
}

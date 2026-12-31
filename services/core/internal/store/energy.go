package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"github.com/vctr/compute-hub/services/core/internal/model"
)

// AddEnergy books a steady draw between two moments, split at full minutes.
func (s *Store) AddEnergy(ctx context.Context, deviceID, kind, state string, from, to time.Time, watts float64, uncertainty int) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	for at := from; at.Before(to); {
		end := at.Truncate(time.Minute).Add(time.Minute)
		if end.After(to) {
			end = to
		}
		seconds := end.Sub(at).Seconds()
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO energy_minutes (device_id, minute, kind, watt_seconds, seconds, min_watts, max_watts, uncertainty) VALUES (?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT (device_id, minute, kind) DO UPDATE SET watt_seconds = watt_seconds + excluded.watt_seconds, seconds = seconds + excluded.seconds,
				uncertainty=max(coalesce(uncertainty,0),excluded.uncertainty), min_watts = min(min_watts, excluded.min_watts), max_watts = max(max_watts, excluded.max_watts)
		`, deviceID, at.Unix()/60, kind, watts*seconds, seconds, watts, watts, uncertainty); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO energy_hours (device_id, hour, kind, state, watt_seconds, seconds, min_watts, max_watts, uncertainty) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT (device_id, hour, kind, state) DO UPDATE SET watt_seconds = watt_seconds + excluded.watt_seconds, seconds = seconds + excluded.seconds,
				uncertainty=max(coalesce(uncertainty,0),excluded.uncertainty), min_watts = min(min_watts, excluded.min_watts), max_watts = max(max_watts, excluded.max_watts)
		`, deviceID, at.Unix()/3600, kind, state, watts*seconds, seconds, watts, watts, uncertainty); err != nil {
			return err
		}
		at = end
	}
	return tx.Commit()
}

// EnergySums adds up the hours of each slice in the database, so that a year
// costs a few rows and not thousands. An empty deviceID means all devices.
func (s *Store) EnergySums(ctx context.Context, deviceID string, parts []model.EnergySlice) ([]model.EnergySum, error) {
	if len(parts) == 0 {
		return nil, nil
	}
	args := make([]any, 0, len(parts)*3+2)
	for i, p := range parts {
		args = append(args, i, p.From.Unix()/3600, p.To.Unix()/3600)
	}
	args = append(args, deviceID, deviceID)
	rows, err := s.db.QueryContext(ctx, `
		WITH slice(i, a, b) AS (VALUES `+strings.TrimSuffix(strings.Repeat("(?, ?, ?), ", len(parts)), ", ")+`)
		SELECT slice.i, h.device_id, h.kind, h.state, sum(h.watt_seconds), sum(h.seconds), min(h.min_watts), max(h.max_watts), coalesce(max(h.uncertainty),0)
		FROM devices d CROSS JOIN slice JOIN energy_hours h ON h.device_id = d.id AND h.hour >= slice.a AND h.hour < slice.b
		WHERE ? = '' OR d.id = ?
		GROUP BY slice.i, h.device_id, h.kind, h.state
	`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.EnergySum{}
	for rows.Next() {
		var e model.EnergySum
		if err := rows.Scan(&e.Slice, &e.DeviceID, &e.Kind, &e.State, &e.WattSeconds, &e.Seconds, &e.MinWatts, &e.MaxWatts, &e.Uncertainty); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// AddPowerHistory puts the draw into the buckets of MetricHistory. A meter at
// the socket also counts while the device is off, so buckets may be added.
func (s *Store) AddPowerHistory(ctx context.Context, deviceID string, since time.Time, bucket time.Duration, points []model.MetricBucket) ([]model.MetricBucket, error) {
	size := max(int64(bucket/time.Second), 1)
	rows, err := s.db.QueryContext(ctx, `
		SELECT minute * 60 / ? * ?, kind, sum(watt_seconds), sum(seconds), min(min_watts), max(max_watts)
		FROM energy_minutes WHERE device_id = ? AND minute >= ? GROUP BY 1, 2
	`, size, size, deviceID, since.Unix()/60)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	at := map[int64]int{}
	for i, p := range points {
		at[p.Start.Unix()] = i
	}
	covered := map[int64]float64{}
	for rows.Next() {
		var key int64
		var kind string
		var energy, seconds, low, high float64
		if err := rows.Scan(&key, &kind, &energy, &seconds, &low, &high); err != nil {
			return nil, err
		}
		if seconds <= 0 {
			continue
		}
		i, ok := at[key]
		if !ok {
			i = len(points)
			points, at[key] = append(points, model.MetricBucket{Start: time.Unix(key, 0).UTC()}), i
		}
		// One bucket shows one kind: the whole device before its parts, then
		// the one that covers most of the time.
		p, whole := &points[i], kind != model.PowerParts
		if had := p.PowerKind != "" && p.PowerKind != model.PowerParts; p.PowerKind != "" && (had != whole && had || had == whole && covered[key] >= seconds) {
			continue
		}
		avg := energy / seconds
		p.PowerAvg, p.PowerMin, p.PowerMax, p.PowerKind = &avg, &low, &high, kind
		covered[key] = seconds
	}
	slices.SortFunc(points, func(a, b model.MetricBucket) int { return a.Start.Compare(b.Start) })
	return points, rows.Err()
}

// PruneEnergy drops the minutes before cutoff. The hours stay.
func (s *Store) PruneEnergy(ctx context.Context, cutoff time.Time) (int64, error) {
	res, err := s.db.ExecContext(ctx, `DELETE FROM energy_minutes WHERE minute < ?`, cutoff.Unix()/60)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// ---------- prices and settings ----------

func (s *Store) EnergyTariffs(ctx context.Context) ([]model.EnergyTariff, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT valid_from, chf_per_kwh FROM energy_tariffs ORDER BY valid_from`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.EnergyTariff{}
	for rows.Next() {
		var t model.EnergyTariff
		if err := rows.Scan(&t.From, &t.CHFPerKWh); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func (s *Store) SetEnergyTariffs(ctx context.Context, tariffs []model.EnergyTariff) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `DELETE FROM energy_tariffs`); err != nil {
		return err
	}
	for _, t := range tariffs {
		if _, err := tx.ExecContext(ctx, `INSERT INTO energy_tariffs (valid_from, chf_per_kwh) VALUES (?, ?)`, t.From, t.CHFPerKWh); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) EnergySettings(ctx context.Context) (map[string]model.EnergySettings, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT device_id, idle_watts, max_watts, meter_kind, meter_address, meter_entity FROM energy_settings`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]model.EnergySettings{}
	for rows.Next() {
		var id string
		var idle, full sql.NullFloat64
		var m model.EnergyMeter
		if err := rows.Scan(&id, &idle, &full, &m.Kind, &m.Address, &m.Entity); err != nil {
			return nil, err
		}
		var set model.EnergySettings
		if idle.Valid && full.Valid {
			set.IdleWatts, set.MaxWatts = &idle.Float64, &full.Float64
		}
		if m.Kind != "" {
			set.Meter = &m
		}
		out[id] = set
	}
	return out, rows.Err()
}

func (s *Store) SetEnergySettings(ctx context.Context, deviceID string, set model.EnergySettings) error {
	m := model.EnergyMeter{}
	if set.Meter != nil {
		m = *set.Meter
	}
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO energy_settings (device_id, idle_watts, max_watts, meter_kind, meter_address, meter_entity) VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT (device_id) DO UPDATE SET idle_watts = excluded.idle_watts, max_watts = excluded.max_watts,
			meter_kind = excluded.meter_kind, meter_address = excluded.meter_address, meter_entity = excluded.meter_entity
	`, deviceID, set.IdleWatts, set.MaxWatts, m.Kind, m.Address, m.Entity)
	return err
}

// WorkflowRunningOn reports whether a workflow is doing something on the device
// right now. Waiting for the device to become unused is no work.
func (s *Store) WorkflowRunningOn(ctx context.Context, deviceID string) (bool, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT steps_state_json FROM jobs WHERE status = 'running' AND kind = 'workflow'`)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return false, err
		}
		var steps []model.JobStepState
		if json.Unmarshal([]byte(raw), &steps) == nil && slices.ContainsFunc(steps, func(st model.JobStepState) bool {
			return st.DeviceID == deviceID && st.Status == "running" && st.Type != "sleep_when_idle" && st.Type != "wake_device"
		}) {
			return true, nil
		}
	}
	return false, rows.Err()
}

func (s *Store) EnergyTracking(ctx context.Context) (bool, error) {
	var on bool
	err := s.db.QueryRowContext(ctx, "SELECT enabled FROM energy_tracking WHERE id=1").Scan(&on)
	return on, err
}
func (s *Store) SetEnergyTracking(ctx context.Context, on bool) error {
	_, err := s.db.ExecContext(ctx, "UPDATE energy_tracking SET enabled=? WHERE id=1", on)
	return err
}
func (s *Store) Calibration(ctx context.Context, id string) (model.Calibration, error) {
	var c model.Calibration
	var fit string
	err := s.db.QueryRowContext(ctx, "SELECT gain,battery_gain,fit FROM energy_calibration WHERE device_id=?", id).Scan(&c.Gain, &c.Battery, &fit)
	if err == nil {
		err = json.Unmarshal([]byte(fit), &c.Fit)
	}
	if err == sql.ErrNoRows {
		return c, nil
	}
	return c, err
}
func (s *Store) SaveCalibration(ctx context.Context, id string, c model.Calibration) error {
	fit, err := json.Marshal(c.Fit)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, "INSERT INTO energy_calibration(device_id,gain,battery_gain,fit) VALUES(?,?,?,?) ON CONFLICT(device_id) DO UPDATE SET gain=excluded.gain,battery_gain=excluded.battery_gain,fit=excluded.fit", id, c.Gain, c.Battery, string(fit))
	return err
}

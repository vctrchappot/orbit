package store

import (
	"context"
	"encoding/json"
	"strings"
	"time"
)

// SetDeviceLabels stores a device's group and tags, cleaned up.
func (s *Store) SetDeviceLabels(ctx context.Context, deviceID, group string, tags []string) error {
	clean, seen := []string{}, map[string]bool{}
	for _, t := range tags {
		t = clip(strings.ToLower(strings.TrimSpace(t)), 30)
		if t != "" && !seen[t] && len(clean) < 12 {
			clean, seen[t] = append(clean, t), true
		}
	}
	b, err := json.Marshal(clean)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `
		INSERT INTO device_labels (device_id, group_name, tags_json) VALUES (?, ?, ?)
		ON CONFLICT(device_id) DO UPDATE SET group_name = excluded.group_name, tags_json = excluded.tags_json
	`, deviceID, clip(strings.TrimSpace(group), 40), string(b))
	return err
}

// Watch is a service that should keep running.
type Watch struct {
	DeviceID    string    `json:"device_id"`
	Service     string    `json:"service"`
	Target      string    `json:"target"`
	Attempts    int       `json:"attempts"`
	LastAttempt time.Time `json:"last_attempt_at"`
}

func (s *Store) Watches(ctx context.Context, deviceID string) ([]Watch, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT device_id, service, target, attempts, last_attempt_at FROM service_watches WHERE device_id = ?`, deviceID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Watch{}
	for rows.Next() {
		var w Watch
		var last string
		if err := rows.Scan(&w.DeviceID, &w.Service, &w.Target, &w.Attempts, &last); err != nil {
			return nil, err
		}
		w.LastAttempt = parseTime(last)
		out = append(out, w)
	}
	return out, rows.Err()
}

func (s *Store) SetWatch(ctx context.Context, deviceID, service, target string, on bool) error {
	q := `DELETE FROM service_watches WHERE device_id = ? AND service = ? AND target = ?`
	if on {
		q = `INSERT INTO service_watches (device_id, service, target) VALUES (?, ?, ?)
		     ON CONFLICT(device_id, service, target) DO UPDATE SET attempts = 0, last_attempt_at = ''`
	}
	_, err := s.db.ExecContext(ctx, q, deviceID, service, target)
	return err
}

func (s *Store) SetWatchAttempts(ctx context.Context, w Watch) error {
	last := ""
	if !w.LastAttempt.IsZero() {
		last = formatTime(w.LastAttempt)
	}
	_, err := s.db.ExecContext(ctx, `UPDATE service_watches SET attempts = ?, last_attempt_at = ? WHERE device_id = ? AND service = ? AND target = ?`,
		w.Attempts, last, w.DeviceID, w.Service, w.Target)
	return err
}

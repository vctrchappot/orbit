package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"time"
)

// Pause is a stretch of time without reports, and why. An agent reports what
// it found out; Gaps joins that with what core knows.
type Pause struct {
	From time.Time `json:"from"`
	// To is nil while it lasts.
	To *time.Time `json:"to"`
	// Kind is empty when nothing is known.
	Kind  string `json:"kind"`
	Cause string `json:"cause,omitempty"`
	By    string `json:"by,omitempty"`
}

const (
	pauseCore       = "core" // core itself did not run
	pauseOff        = "off"
	pauseConnection = "connection"
	pauseAgent      = "agent"
	causeOrbit      = "orbit" // asked for through Orbit; By is the person
	maxPauses       = 20
	// clockSkew is how far the clocks of a device and of core may be apart.
	clockSkew = 2 * time.Minute
)

var (
	pauseKinds  = []string{"restart", "shutdown", "crash", pauseOff, "sleep", pauseAgent, pauseConnection}
	pauseCauses = []string{"", "command", "power_button", "update"}
	accountName = regexp.MustCompile(`^[\p{L}\p{N} ._@-]{0,64}$`)
)

// SavePauses stores what an agent reports. It sends the same ones again with
// every connection.
func (s *Store) SavePauses(ctx context.Context, deviceID string, list []Pause) error {
	if len(list) > maxPauses {
		return fmt.Errorf("more than %d pauses", maxPauses)
	}
	now := time.Now()
	for _, p := range list {
		if !slices.Contains(pauseKinds, p.Kind) || !slices.Contains(pauseCauses, p.Cause) || !accountName.MatchString(p.By) {
			return errors.New("unknown kind of pause")
		}
		if p.To == nil || !p.From.Before(*p.To) || p.To.After(now.Add(clockSkew)) {
			return errors.New("invalid times of a pause")
		}
	}
	for _, p := range list {
		if err := s.savePause(ctx, deviceID, p); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) savePause(ctx context.Context, deviceID any, p Pause) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO device_pauses (device_id, from_at, to_at, kind, cause, caused_by)
		VALUES (?, ?, ?, ?, ?, ?) ON CONFLICT DO NOTHING`,
		deviceID, formatTime(p.From), formatTime(*p.To), p.Kind, p.Cause, p.By)
	return err
}

// NoteCoreStart records that core did not run since the last report of any device.
func (s *Store) NoteCoreStart(ctx context.Context, now time.Time, maxGap time.Duration) error {
	var raw sql.NullString
	if err := s.db.QueryRowContext(ctx, `SELECT MAX(recorded_at) FROM device_metrics`).Scan(&raw); err != nil || !raw.Valid {
		return err
	}
	last := parseTime(raw.String)
	if now.Sub(last) <= maxGap {
		return nil
	}
	return s.savePause(ctx, nil, Pause{From: last, To: &now, Kind: pauseCore})
}

// PrunePauses removes what is older than the heartbeats.
func (s *Store) PrunePauses(ctx context.Context, cutoff time.Time) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM device_pauses WHERE to_at < ?`, formatTime(cutoff))
	return err
}

// PauseRecords is everything that can explain a gap since some time.
type PauseRecords struct {
	reported map[string][]Pause // by device; "" is core
	asked    map[string][]Pause // power actions asked for through Orbit, at From
}

func (s *Store) PauseRecords(ctx context.Context, since time.Time) (PauseRecords, error) {
	rec := PauseRecords{reported: map[string][]Pause{}, asked: map[string][]Pause{}}
	read := func(into map[string][]Pause, query string, args ...any) error {
		rows, err := s.db.QueryContext(ctx, query, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id, from, to string
			var p Pause
			if err := rows.Scan(&id, &from, &to, &p.Kind, &p.Cause, &p.By); err != nil {
				return err
			}
			end := parseTime(to)
			p.From, p.To = parseTime(from), &end
			into[id] = append(into[id], p)
		}
		return rows.Err()
	}
	err := read(rec.reported, `SELECT COALESCE(device_id, ''), from_at, to_at, kind, cause, caused_by
		FROM device_pauses WHERE to_at >= ? ORDER BY from_at`, formatTime(since.Add(-clockSkew)))
	if err == nil {
		err = read(rec.asked, `SELECT device_id, created_at, created_at, action_type, ?, requested_by_email
			FROM device_actions WHERE action_type IN ('sleep', 'restart', 'shutdown')
			AND status IN ('dispatched', 'succeeded', 'timeout') AND created_at >= ? ORDER BY created_at`,
			causeOrbit, formatTime(since.Add(-askedBefore)))
	}
	return rec, err
}

// askedBefore is how long an action may take until the device is gone.
const askedBefore = 3 * time.Minute

// Gaps lists when a device did not report between start and now, and why. boot
// is when it last started, as it says itself.
func (rec PauseRecords) Gaps(deviceID string, spans []Span, start, now time.Time, boot *time.Time, online bool, maxGap time.Duration) []Pause {
	out := []Pause{}
	add := func(from, to time.Time, open bool) {
		if to.Sub(from) <= maxGap {
			return
		}
		p := rec.explain(deviceID, from, to, boot, open)
		p.From = from.UTC()
		if !open {
			end := to.UTC()
			p.To = &end
		}
		out = append(out, p)
	}
	last := start
	for _, s := range spans {
		add(last, s.From, false)
		last = s.To
	}
	// A device that is online reports again in a moment.
	if !online || now.Sub(last) > 3*maxGap {
		add(last, now, true)
	}
	return out
}

func (rec PauseRecords) explain(deviceID string, from, to time.Time, boot *time.Time, open bool) Pause {
	var asked *Pause
	for i, a := range rec.asked[deviceID] {
		if !a.From.Before(from.Add(-askedBefore)) && a.From.Before(from.Add(time.Minute)) && a.From.Before(to) {
			asked = &rec.asked[deviceID][i]
		}
	}
	if open {
		if asked == nil {
			return Pause{}
		}
		return Pause{Kind: asked.Kind, Cause: causeOrbit, By: asked.By}
	}
	best := longest(rec.reported[deviceID], from, to)
	// The agent cannot tell that core was the reason, only that it was out of reach.
	if best.Kind == "" || best.Kind == pauseConnection {
		if c := longest(rec.reported[""], from, to); c.Kind != "" {
			return Pause{Kind: c.Kind}
		}
	}
	if best.Kind == "" && boot != nil && !boot.Before(from) && boot.Before(to) {
		best = Pause{Kind: pauseOff} // an agent that does not report pauses yet
	}
	switch {
	case asked == nil:
	case best.Kind == "", best.Kind == pauseOff && asked.Kind != "sleep":
		best = Pause{Kind: asked.Kind, Cause: causeOrbit, By: asked.By}
	case best.Kind == asked.Kind, best.Kind == "restart" && asked.Kind == "shutdown", best.Kind == "shutdown" && asked.Kind == "restart":
		best.Cause, best.By = causeOrbit, asked.By
	}
	return Pause{Kind: best.Kind, Cause: best.Cause, By: best.By}
}

// longest returns the pause that covers most of the time between from and to.
// Being out of reach is the consequence of the others and only counts alone.
func longest(list []Pause, from, to time.Time) Pause {
	var best Pause
	var most time.Duration
	for _, p := range list {
		a, b := p.From, *p.To
		if a.Before(from) {
			a = from
		}
		if b.After(to) {
			b = to
		}
		d := b.Sub(a)
		// Very short overlaps are the edges of something else.
		if d <= 0 || d < to.Sub(from)/4 {
			continue
		}
		weaker := p.Kind == pauseConnection && best.Kind != "" && best.Kind != pauseConnection
		stronger := best.Kind == pauseConnection && p.Kind != pauseConnection
		if stronger || !weaker && d > most {
			best, most = p, d
		}
	}
	return best
}

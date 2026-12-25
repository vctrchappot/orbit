package store

import (
	"context"
	"time"
)

// Span is a stretch of time in which a device kept reporting.
type Span struct {
	From time.Time `json:"from"`
	To   time.Time `json:"to"`
}

// Uptime says how much of a period a device was online, as far as heartbeats tell.
type Uptime struct {
	// From is where counting starts: later than the period when the device was
	// added within it, or when older heartbeats are no longer kept.
	From          time.Time `json:"from"`
	OnlineSeconds int64     `json:"online_seconds"`
	TotalSeconds  int64     `json:"total_seconds"`
}

// OnlineSpans joins each device's heartbeats since `since` into spans. A pause
// longer than maxGap ends a span, so time without data is never drawn as online.
func (s *Store) OnlineSpans(ctx context.Context, since time.Time, maxGap time.Duration) (map[string][]Span, error) {
	return s.onlineSpans(ctx, "", since, maxGap)
}

// DeviceOnlineSpans is OnlineSpans for one device.
func (s *Store) DeviceOnlineSpans(ctx context.Context, deviceID string, since time.Time, maxGap time.Duration) ([]Span, error) {
	all, err := s.onlineSpans(ctx, deviceID, since, maxGap)
	return all[deviceID], err
}

func (s *Store) onlineSpans(ctx context.Context, deviceID string, since time.Time, maxGap time.Duration) (map[string][]Span, error) {
	// Starting one gap early shows whether a device was already online at `since`.
	query := `SELECT device_id, recorded_at FROM device_metrics WHERE recorded_at >= ?`
	args := []any{formatTime(since.Add(-maxGap))}
	if deviceID != "" {
		query += ` AND device_id = ?`
		args = append(args, deviceID)
	}
	rows, err := s.db.QueryContext(ctx, query+` ORDER BY device_id, recorded_at`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string][]Span{}
	for rows.Next() {
		var id, raw string
		if err := rows.Scan(&id, &raw); err != nil {
			return nil, err
		}
		at := parseTime(raw)
		spans := out[id]
		if n := len(spans); n > 0 && at.Sub(spans[n-1].To) <= maxGap {
			spans[n-1].To = at
			continue
		}
		out[id] = append(spans, Span{From: at, To: at})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for id, spans := range out {
		if spans[0].To.Before(since) {
			spans = spans[1:]
		} else if spans[0].From.Before(since) {
			spans[0].From = since
		}
		if len(spans) == 0 {
			delete(out, id)
			continue
		}
		out[id] = spans
	}
	return out, nil
}

// CountUptime adds up the spans between from and to. added is when the device
// got its agent: the time before is unknown, not offline. It returns nil when
// there is nothing to count.
func CountUptime(spans []Span, from, to time.Time, added *time.Time, online bool, maxGap time.Duration) *Uptime {
	if added == nil && len(spans) == 0 {
		return nil
	}
	start := from
	if added != nil && added.After(start) {
		start = *added
	}
	// Set up again, or set up a moment before the first heartbeat.
	if len(spans) > 0 && (added == nil || spans[0].From.Before(start) || (start.After(from) && spans[0].From.Sub(start) <= maxGap)) {
		start = spans[0].From
	}
	if !start.Before(to) {
		return nil
	}
	var sum time.Duration
	for i, s := range spans {
		// The next heartbeat of a device that is online is still on its way.
		if i == len(spans)-1 && online && to.Sub(s.To) <= maxGap {
			s.To = to
		}
		sum += s.To.Sub(s.From)
	}
	return &Uptime{From: start.UTC(), OnlineSeconds: int64(sum / time.Second), TotalSeconds: int64(to.Sub(start) / time.Second)}
}

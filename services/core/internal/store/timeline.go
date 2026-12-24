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

// OnlineSpans joins each device's heartbeats since `since` into spans. A pause
// longer than maxGap ends a span, so time without data is never drawn as online.
func (s *Store) OnlineSpans(ctx context.Context, since time.Time, maxGap time.Duration) (map[string][]Span, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT device_id, recorded_at FROM device_metrics
		WHERE recorded_at >= ? ORDER BY device_id, recorded_at
	`, formatTime(since))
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
	return out, rows.Err()
}

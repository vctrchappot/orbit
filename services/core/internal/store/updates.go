package store

import (
	"context"
	"time"
)

// HasInFlightAction reports whether the device already runs an action of a type.
func (s *Store) HasInFlightAction(ctx context.Context, deviceID, actionType string) (bool, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `
		SELECT COUNT(*) FROM device_actions
		WHERE device_id = ? AND action_type = ? AND status IN ('queued', 'dispatched')
	`, deviceID, actionType).Scan(&n)
	return n > 0, err
}

// ExpireActions times out in-flight actions of a type created before cutoff and
// returns their IDs.
func (s *Store) ExpireActions(ctx context.Context, actionType string, cutoff time.Time, message string) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `
		UPDATE device_actions SET status = 'timeout', message = ?, completed_at = ?
		WHERE action_type = ? AND status IN ('queued', 'dispatched') AND created_at < ?
		RETURNING id
	`, message, formatTime(time.Now().UTC()), actionType, formatTime(cutoff))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

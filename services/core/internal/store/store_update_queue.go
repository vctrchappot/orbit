package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// QueuedUpdate is one device's requested agent update.
type QueuedUpdate struct {
	DeviceID      string
	TargetVersion string
	ActionID      string
	UserID        *string
	Email         string
	CreatedAt     time.Time
	// From the linked action; empty while still waiting for the device.
	ActionStatus  string
	ActionMessage string
}

// EnqueueUpdate replaces any earlier request for the device.
func (s *Store) EnqueueUpdate(ctx context.Context, q QueuedUpdate) error {
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO update_queue (device_id, target_version, action_id, requested_by_user_id, requested_by_email, created_at)
		VALUES (?, ?, '', ?, ?, ?)
		ON CONFLICT(device_id) DO UPDATE SET target_version = excluded.target_version, action_id = '',
			requested_by_user_id = excluded.requested_by_user_id, requested_by_email = excluded.requested_by_email, created_at = excluded.created_at
	`, q.DeviceID, q.TargetVersion, q.UserID, q.Email, formatTime(time.Now().UTC()))
	return err
}

const queuedSelect = `
	SELECT q.device_id, q.target_version, q.action_id, q.requested_by_user_id, q.requested_by_email, q.created_at,
	       COALESCE(a.status, ''), COALESCE(a.message, '')
	FROM update_queue q LEFT JOIN device_actions a ON a.id = q.action_id`

func scanQueued(row interface{ Scan(...any) error }) (QueuedUpdate, error) {
	var q QueuedUpdate
	var user sql.NullString
	var created string
	err := row.Scan(&q.DeviceID, &q.TargetVersion, &q.ActionID, &user, &q.Email, &created, &q.ActionStatus, &q.ActionMessage)
	if user.Valid {
		q.UserID = &user.String
	}
	q.CreatedAt = parseTime(created)
	return q, err
}

// QueuedUpdate returns the request for one device, if any.
func (s *Store) QueuedUpdate(ctx context.Context, deviceID string) (QueuedUpdate, bool, error) {
	q, err := scanQueued(s.db.QueryRowContext(ctx, queuedSelect+` WHERE q.device_id = ?`, deviceID))
	if errors.Is(err, sql.ErrNoRows) {
		return QueuedUpdate{}, false, nil
	}
	return q, err == nil, err
}

// QueuedUpdates returns every request by device id.
func (s *Store) QueuedUpdates(ctx context.Context) (map[string]QueuedUpdate, error) {
	rows, err := s.db.QueryContext(ctx, queuedSelect)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]QueuedUpdate{}
	for rows.Next() {
		q, err := scanQueued(rows)
		if err != nil {
			return nil, err
		}
		out[q.DeviceID] = q
	}
	return out, rows.Err()
}

func (s *Store) SetQueuedAction(ctx context.Context, deviceID, actionID string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE update_queue SET action_id = ? WHERE device_id = ?`, actionID, deviceID)
	return err
}

func (s *Store) RemoveQueuedUpdate(ctx context.Context, deviceID string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM update_queue WHERE device_id = ?`, deviceID)
	return err
}

// ProgressAction updates the message of an in-flight action of this device.
func (s *Store) ProgressAction(ctx context.Context, deviceID, actionID, message string) error {
	res, err := s.db.ExecContext(ctx, `
		UPDATE device_actions SET message = ? WHERE id = ? AND device_id = ? AND status IN ('queued', 'dispatched')
	`, message, actionID, deviceID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

package store

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/vctr/compute-hub/services/core/internal/auth"
	"github.com/vctr/compute-hub/services/core/internal/model"
)

func (s *Store) CreateRemoteSession(ctx context.Context, rs model.RemoteSession) (model.RemoteSession, error) {
	if rs.ID == "" {
		rs.ID = auth.GenerateID("rses")
	}
	if rs.StartedAt.IsZero() {
		rs.StartedAt = time.Now().UTC()
	}
	var endedAt any
	if rs.EndedAt != nil {
		endedAt = formatTime(*rs.EndedAt)
	}
	var dur any
	if rs.DurationSeconds != nil {
		dur = *rs.DurationSeconds
	}
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO remote_sessions (
			id, device_id, user_id, user_email, kind, target_host, target_port,
			ssh_username, status, error_message, started_at, ended_at, duration_seconds
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, rs.ID, rs.DeviceID, rs.UserID, rs.UserEmail, rs.Kind, rs.TargetHost, rs.TargetPort,
		rs.SSHUsername, rs.Status, rs.ErrorMessage, formatTime(rs.StartedAt), endedAt, dur)
	if err != nil {
		return model.RemoteSession{}, err
	}
	return s.GetRemoteSession(ctx, rs.ID)
}

func (s *Store) UpdateRemoteSessionStatus(ctx context.Context, id, status, errMsg string) (model.RemoteSession, error) {
	cur, err := s.GetRemoteSession(ctx, id)
	if err != nil {
		return model.RemoteSession{}, err
	}
	now := time.Now().UTC()
	var endedAt any
	var dur any
	if status == "closed" || status == "terminated" || status == "failed" {
		endedAt = formatTime(now)
		sec := int64(now.Sub(cur.StartedAt).Seconds())
		if sec < 0 {
			sec = 0
		}
		dur = sec
	}
	_, err = s.db.ExecContext(ctx, `
		UPDATE remote_sessions
		SET status = ?, error_message = ?, ended_at = COALESCE(?, ended_at), duration_seconds = COALESCE(?, duration_seconds)
		WHERE id = ?
	`, status, errMsg, endedAt, dur, id)
	if err != nil {
		return model.RemoteSession{}, err
	}
	return s.GetRemoteSession(ctx, id)
}

func (s *Store) GetRemoteSession(ctx context.Context, id string) (model.RemoteSession, error) {
	row := s.db.QueryRowContext(ctx, `
		SELECT id, device_id, user_id, user_email, kind, target_host, target_port,
		       ssh_username, status, error_message, started_at, ended_at, duration_seconds
		FROM remote_sessions WHERE id = ?
	`, id)
	rs, err := scanRemoteSession(row)
	if errors.Is(err, sql.ErrNoRows) {
		return model.RemoteSession{}, ErrNotFound
	}
	return rs, err
}

func (s *Store) ListRemoteSessions(ctx context.Context, deviceID string, limit int) ([]model.RemoteSession, error) {
	if limit <= 0 || limit > 100 {
		limit = 50
	}
	var rows *sql.Rows
	var err error
	if deviceID != "" {
		rows, err = s.db.QueryContext(ctx, `
			SELECT id, device_id, user_id, user_email, kind, target_host, target_port,
			       ssh_username, status, error_message, started_at, ended_at, duration_seconds
			FROM remote_sessions WHERE device_id = ? ORDER BY started_at DESC LIMIT ?
		`, deviceID, limit)
	} else {
		rows, err = s.db.QueryContext(ctx, `
			SELECT id, device_id, user_id, user_email, kind, target_host, target_port,
			       ssh_username, status, error_message, started_at, ended_at, duration_seconds
			FROM remote_sessions ORDER BY started_at DESC LIMIT ?
		`, limit)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.RemoteSession{}
	for rows.Next() {
		rs, err := scanRemoteSession(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, rs)
	}
	return out, rows.Err()
}

func (s *Store) CloseStaleActiveSessionsOnBoot(ctx context.Context) error {
	now := formatTime(time.Now().UTC())
	_, err := s.db.ExecContext(ctx, `
		UPDATE remote_sessions
		SET status = 'closed', error_message = 'Control plane restarted', ended_at = ?
		WHERE status IN ('pending', 'active')
	`, now)
	return err
}

func scanRemoteSession(scanner interface{ Scan(dest ...any) error }) (model.RemoteSession, error) {
	var rs model.RemoteSession
	var uid, endedAt sql.NullString
	var dur sql.NullInt64
	var startedAt string
	err := scanner.Scan(
		&rs.ID, &rs.DeviceID, &uid, &rs.UserEmail, &rs.Kind, &rs.TargetHost, &rs.TargetPort,
		&rs.SSHUsername, &rs.Status, &rs.ErrorMessage, &startedAt, &endedAt, &dur,
	)
	if err != nil {
		return model.RemoteSession{}, err
	}
	if uid.Valid {
		v := uid.String
		rs.UserID = &v
	}
	rs.StartedAt = parseTime(startedAt)
	rs.EndedAt = parseNullTime(endedAt)
	if dur.Valid {
		v := dur.Int64
		rs.DurationSeconds = &v
	}
	return rs, nil
}

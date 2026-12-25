package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/vctr/compute-hub/services/core/internal/auth"
	"github.com/vctr/compute-hub/services/core/internal/model"
	"github.com/vctr/compute-hub/services/core/internal/workloads"
)

// WorkloadRow is a wanted workload with what only the control plane needs.
type WorkloadRow struct {
	workloads.Workload
	DeviceID  string
	Template  string
	Access    []workloads.Access
	CreatedBy string
	CreatedAt time.Time
}

// CreateWorkloadSetup returns a token that sets up the workload account of one
// device once. A new one replaces the one before; a working account stays.
func (s *Store) CreateWorkloadSetup(ctx context.Context, deviceID string, ttl time.Duration) (string, time.Time, error) {
	raw, hash, _, err := auth.GenerateToken("chs_", 24)
	if err != nil {
		return "", time.Time{}, err
	}
	expires := time.Now().UTC().Add(ttl)
	_, err = s.db.ExecContext(ctx, `
		INSERT INTO workload_accounts (device_id, setup_hash, setup_expires_at) VALUES (?, ?, ?)
		ON CONFLICT(device_id) DO UPDATE SET setup_hash = excluded.setup_hash, setup_expires_at = excluded.setup_expires_at
	`, deviceID, hash, formatTime(expires))
	return raw, expires, err
}

// EnrollWorkloads trades the setup token for the account's own token. It works
// only for the device that the token was made for, and only once.
func (s *Store) EnrollWorkloads(ctx context.Context, deviceID, setupToken string) (string, error) {
	raw, hash, prefix, err := auth.GenerateToken("chw_", 32)
	if err != nil {
		return "", err
	}
	now := formatTime(time.Now().UTC())
	res, err := s.db.ExecContext(ctx, `
		UPDATE workload_accounts SET token_hash = ?, token_prefix = ?, enrolled_at = ?, setup_hash = NULL, setup_expires_at = NULL
		WHERE device_id = ? AND setup_hash = ? AND setup_expires_at > ?
	`, hash, prefix, now, deviceID, auth.HashToken(setupToken), now)
	if err != nil {
		return "", err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return "", ErrInvalidToken
	}
	return raw, nil
}

// GetDeviceByWorkloadTokenHash finds the device whose workload account has the token.
func (s *Store) GetDeviceByWorkloadTokenHash(ctx context.Context, hash string) (model.Device, error) {
	var id string
	err := s.db.QueryRowContext(ctx, `SELECT device_id FROM workload_accounts WHERE token_hash = ?`, hash).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return model.Device{}, ErrNotFound
	}
	if err != nil {
		return model.Device{}, err
	}
	return s.GetDevice(ctx, id)
}

// WorkloadAccountReady reports whether the device has a workload account.
func (s *Store) WorkloadAccountReady(ctx context.Context, deviceID string) (bool, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(1) FROM workload_accounts WHERE device_id = ? AND token_hash IS NOT NULL`, deviceID).Scan(&n)
	return n > 0, err
}

// RevokeWorkloadAccount takes the token away. The list of workloads stays, so
// that setting the account up again brings them back.
func (s *Store) RevokeWorkloadAccount(ctx context.Context, deviceID string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM workload_accounts WHERE device_id = ?`, deviceID)
	return err
}

// ForgetWorkloads drops the workloads of a device whose account was deleted there.
func (s *Store) ForgetWorkloads(ctx context.Context, deviceID string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM workloads WHERE device_id = ?`, deviceID)
	return err
}

func (s *Store) CreateWorkload(ctx context.Context, w WorkloadRow) error {
	containers, err := json.Marshal(w.Containers)
	if err != nil {
		return err
	}
	access, err := json.Marshal(w.Access)
	if err != nil {
		return err
	}
	now := formatTime(w.CreatedAt)
	_, err = s.db.ExecContext(ctx, `
		INSERT INTO workloads (id, device_id, name, template, wanted, revision, containers_json, access_json, backup_hour, created_by, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, w.ID, w.DeviceID, w.Name, w.Template, w.Wanted, w.Revision, string(containers), string(access), w.BackupHour, w.CreatedBy, now, now)
	return err
}

// ChangeWorkload saves new settings, unless somebody else changed it meanwhile.
func (s *Store) ChangeWorkload(ctx context.Context, w WorkloadRow) error {
	containers, err := json.Marshal(w.Containers)
	if err != nil {
		return err
	}
	access, err := json.Marshal(w.Access)
	if err != nil {
		return err
	}
	res, err := s.db.ExecContext(ctx, `
		UPDATE workloads SET name = ?, containers_json = ?, access_json = ?, revision = ?, edited = ?, updated_at = ?
		WHERE id = ? AND device_id = ? AND revision = ? AND wanted != 'removed'
	`, w.Name, string(containers), string(access), w.Revision, w.Edited, formatTime(time.Now().UTC()), w.ID, w.DeviceID, w.Revision-1)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Store) ListWorkloads(ctx context.Context, deviceID string) ([]WorkloadRow, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, device_id, name, template, wanted, delete_data, revision, edited, backup_hour, containers_json, access_json, created_by, created_at
		FROM workloads WHERE device_id = ? ORDER BY created_at, id
	`, deviceID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []WorkloadRow{}
	for rows.Next() {
		var w WorkloadRow
		var containers, access, created string
		if err := rows.Scan(&w.ID, &w.DeviceID, &w.Name, &w.Template, &w.Wanted, &w.DeleteData, &w.Revision, &w.Edited, &w.BackupHour, &containers, &access, &w.CreatedBy, &created); err != nil {
			return nil, err
		}
		if err := errors.Join(json.Unmarshal([]byte(containers), &w.Containers), json.Unmarshal([]byte(access), &w.Access)); err != nil {
			return nil, err
		}
		w.CreatedAt = parseTime(created)
		out = append(out, w)
	}
	return out, rows.Err()
}

// SetWorkloadWanted changes what should happen and counts the revision up, so
// that asking for "running" again also restarts what had given up. A removal is final.
func (s *Store) SetWorkloadWanted(ctx context.Context, deviceID, id, wanted string, deleteData bool) error {
	res, err := s.db.ExecContext(ctx, `
		UPDATE workloads SET wanted = ?, delete_data = ?, revision = revision + 1, updated_at = ?
		WHERE id = ? AND device_id = ? AND wanted != 'removed'
	`, wanted, deleteData, formatTime(time.Now().UTC()), id, deviceID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// SetWorkloadBackupHour plans the daily backup; nil turns it off.
func (s *Store) SetWorkloadBackupHour(ctx context.Context, deviceID, id string, hour *int) error {
	res, err := s.db.ExecContext(ctx, `
		UPDATE workloads SET backup_hour = ?, revision = revision + 1, updated_at = ?
		WHERE id = ? AND device_id = ? AND wanted != 'removed'
	`, hour, formatTime(time.Now().UTC()), id, deviceID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// FinishWorkloadRemoval deletes the entry once the device says it is gone.
func (s *Store) FinishWorkloadRemoval(ctx context.Context, deviceID, id string, revision int64) (bool, error) {
	res, err := s.db.ExecContext(ctx, `DELETE FROM workloads WHERE id = ? AND device_id = ? AND wanted = 'removed' AND revision = ?`, id, deviceID, revision)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

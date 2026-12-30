package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"maps"
	"slices"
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
	// LastUpdate is how the last update ended.
	LastUpdate *workloads.UpdateResult
	// Previous are the versions that ran before, newest first.
	Previous []PastVersion
	// KeptAt is set when only the data is left on the device.
	KeptAt time.Time
	// ServiceAccountID is the owner; empty for the people who use Orbit. The rest is
	// only set together with it.
	ServiceAccountID string
	ServiceName      string
	// Reference is the owner's own name for it.
	Reference string
	// BlueprintID is what it was made from, until a person changes its settings.
	BlueprintID string
	// BlueprintBefore is what counts again when the running update fails.
	BlueprintBefore string
}

// PastVersion is what ran until an update or a change replaced it.
type PastVersion struct {
	// ID is the revision that replaced it.
	ID    int64     `json:"id"`
	Until time.Time `json:"until"`
	// Images by container.
	Images map[string]workloads.Version `json:"images"`
}

const maxPrevious = 5

// Remember keeps the images of before, when they are others than now.
func (w *WorkloadRow) Remember(before []workloads.Container, now time.Time) {
	images := func(list []workloads.Container) map[string]workloads.Version {
		out := map[string]workloads.Version{}
		for _, c := range list {
			out[c.Name] = workloads.Version{Image: c.Image, Tag: c.Tag}
		}
		return out
	}
	same := func(a, b map[string]workloads.Version) bool {
		return maps.EqualFunc(a, b, func(x, y workloads.Version) bool { return x.Image == y.Image })
	}
	old, current := images(before), images(w.Containers)
	if same(old, current) {
		return
	}
	list := slices.DeleteFunc(slices.Clone(w.Previous), func(p PastVersion) bool { return same(p.Images, old) || same(p.Images, current) })
	list = slices.Insert(list, 0, PastVersion{ID: w.Revision, Until: now.UTC(), Images: old})
	w.Previous = list[:min(len(list), maxPrevious)]
}

// optional is NULL for a nil pointer and JSON otherwise.
func optional[T any](v *T) (any, error) {
	if v == nil {
		return nil, nil
	}
	raw, err := json.Marshal(v)
	return string(raw), err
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
	if err == nil { // the logins were in the account, too
		_, err = s.db.ExecContext(ctx, `DELETE FROM service_registries WHERE device_id = ?`, deviceID)
	}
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
		INSERT INTO workloads (id, device_id, name, template, wanted, revision, containers_json, access_json, backup_hour, created_by, created_at, updated_at, service_account_id, reference, blueprint_id)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, NULLIF(?, ''), ?, ?)
	`, w.ID, w.DeviceID, w.Name, w.Template, w.Wanted, w.Revision, string(containers), string(access), w.BackupHour, w.CreatedBy, now, now, w.ServiceAccountID, w.Reference, w.BlueprintID)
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
	update, err := optional(w.Update)
	if err != nil {
		return err
	}
	last, err := optional(w.LastUpdate)
	if err != nil {
		return err
	}
	previous, err := json.Marshal(w.Previous)
	if err != nil {
		return err
	}
	res, err := s.db.ExecContext(ctx, `
		UPDATE workloads SET name = ?, containers_json = ?, access_json = ?, revision = ?, edited = ?, update_json = ?, last_update_json = ?, history_json = ?, updated_at = ?, blueprint_id = ?, blueprint_before = ?
		WHERE id = ? AND device_id = ? AND revision = ? AND wanted != 'removed'
	`, w.Name, string(containers), string(access), w.Revision, w.Edited, update, last, string(previous), formatTime(time.Now().UTC()), w.BlueprintID, w.BlueprintBefore, w.ID, w.DeviceID, w.Revision-1)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Store) ListWorkloads(ctx context.Context, deviceID string) ([]WorkloadRow, error) {
	return s.listWorkloads(ctx, `w.device_id = ? AND w.kept_at IS NULL`, deviceID)
}

// ListKeptWorkloads are the removed ones whose data is still on the device.
func (s *Store) ListKeptWorkloads(ctx context.Context, deviceID string) ([]WorkloadRow, error) {
	return s.listWorkloads(ctx, `w.device_id = ? AND w.kept_at IS NOT NULL`, deviceID)
}

// ListServiceWorkloads are all of one service account, on every device, with the kept ones.
func (s *Store) ListServiceWorkloads(ctx context.Context, accountID string) ([]WorkloadRow, error) {
	return s.listWorkloads(ctx, `w.service_account_id = ?`, accountID)
}

func (s *Store) listWorkloads(ctx context.Context, where, id string) ([]WorkloadRow, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT w.id, w.device_id, w.name, w.template, w.wanted, w.delete_data, w.revision, w.edited, w.backup_hour, w.containers_json, w.access_json, w.created_by, w.created_at,
			w.update_json, w.last_update_json, w.history_json, w.kept_at, COALESCE(a.id, ''), COALESCE(a.name, ''), w.reference, w.blueprint_id, w.blueprint_before
		FROM workloads w LEFT JOIN service_accounts a ON a.id = w.service_account_id WHERE `+where+` ORDER BY w.created_at, w.id
	`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []WorkloadRow{}
	for rows.Next() {
		var w WorkloadRow
		var containers, access, created string
		var update, last, history, keptAt sql.NullString
		if err := rows.Scan(&w.ID, &w.DeviceID, &w.Name, &w.Template, &w.Wanted, &w.DeleteData, &w.Revision, &w.Edited, &w.BackupHour, &containers, &access, &w.CreatedBy, &created, &update, &last, &history, &keptAt,
			&w.ServiceAccountID, &w.ServiceName, &w.Reference, &w.BlueprintID, &w.BlueprintBefore); err != nil {
			return nil, err
		}
		if err := errors.Join(json.Unmarshal([]byte(containers), &w.Containers), json.Unmarshal([]byte(access), &w.Access)); err != nil {
			return nil, err
		}
		if update.Valid {
			if err := json.Unmarshal([]byte(update.String), &w.Update); err != nil {
				return nil, err
			}
		}
		if last.Valid {
			if err := json.Unmarshal([]byte(last.String), &w.LastUpdate); err != nil {
				return nil, err
			}
		}
		if history.Valid {
			if err := json.Unmarshal([]byte(history.String), &w.Previous); err != nil {
				return nil, err
			}
		}
		if keptAt.Valid {
			w.KeptAt = parseTime(keptAt.String)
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

// SetWorkloadAccess saves who may use the ways in. The device's workload agent has
// nothing to do with that, so it is no new revision.
func (s *Store) SetWorkloadAccess(ctx context.Context, w WorkloadRow) error {
	access, err := json.Marshal(w.Access)
	if err != nil {
		return err
	}
	res, err := s.db.ExecContext(ctx, `
		UPDATE workloads SET access_json = ?, updated_at = ? WHERE id = ? AND device_id = ? AND revision = ? AND wanted != 'removed' AND kept_at IS NULL
	`, string(access), formatTime(time.Now().UTC()), w.ID, w.DeviceID, w.Revision)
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

// TakeKeptWorkload makes a kept workload a wish again: to run, or to be deleted
// with its data.
func (s *Store) TakeKeptWorkload(ctx context.Context, w WorkloadRow) error {
	containers, err := json.Marshal(w.Containers)
	if err != nil {
		return err
	}
	access, err := json.Marshal(w.Access)
	if err != nil {
		return err
	}
	res, err := s.db.ExecContext(ctx, `
		UPDATE workloads SET kept_at = NULL, wanted = ?, delete_data = ?, containers_json = ?, access_json = ?, revision = ?, updated_at = ?
		WHERE id = ? AND device_id = ? AND revision = ? AND kept_at IS NOT NULL
	`, w.Wanted, w.DeleteData, string(containers), string(access), w.Revision, formatTime(time.Now().UTC()), w.ID, w.DeviceID, w.Revision-1)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// FinishWorkloadRemoval deletes the entry once the device says it is gone. When
// its data stays there, the entry is kept, so that somebody can find it again.
func (s *Store) FinishWorkloadRemoval(ctx context.Context, deviceID, id string, revision int64) (bool, error) {
	list, err := s.ListWorkloads(ctx, deviceID)
	if err != nil {
		return false, err
	}
	if i := slices.IndexFunc(list, func(w WorkloadRow) bool { return w.ID == id }); i >= 0 && !list[i].DeleteData && list[i].HasData() {
		res, err := s.db.ExecContext(ctx, `UPDATE workloads SET kept_at = ? WHERE id = ? AND device_id = ? AND wanted = 'removed' AND delete_data = 0 AND revision = ?`,
			formatTime(time.Now().UTC()), id, deviceID, revision)
		if err != nil {
			return false, err
		}
		n, _ := res.RowsAffected()
		return n > 0, nil
	}
	// The device says it again until the list no longer names it. That must not
	// delete an entry that is kept.
	res, err := s.db.ExecContext(ctx, `DELETE FROM workloads WHERE id = ? AND device_id = ? AND wanted = 'removed' AND revision = ? AND kept_at IS NULL`, id, deviceID, revision)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/vctr/compute-hub/services/core/internal/model"
	"github.com/vctr/compute-hub/services/core/internal/security"
)

func optTime(t *time.Time) string {
	if t == nil {
		return ""
	}
	return formatTime(*t)
}

func readTime(raw string) *time.Time {
	if raw == "" {
		return nil
	}
	t := parseTime(raw)
	return &t
}

func toJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func affected(res sql.Result, err error) error {
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err == nil && n == 0 {
		return ErrNotFound
	}
	return nil
}

func scanAll[T any](rows *sql.Rows, err error, scan func(*sql.Rows) (T, error)) ([]T, error) {
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []T{}
	for rows.Next() {
		v, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// ---------- reports ----------

func (s *Store) SaveSecurityReport(ctx context.Context, deviceID string, r security.Report) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO security_reports (device_id, report_json, collected_at) VALUES (?, ?, ?)
		ON CONFLICT(device_id) DO UPDATE SET report_json = excluded.report_json, collected_at = excluded.collected_at`,
		deviceID, toJSON(r), formatTime(r.CollectedAt))
	return err
}

func (s *Store) SecurityReport(ctx context.Context, deviceID string) (security.Report, error) {
	var raw string
	var r security.Report
	err := s.db.QueryRowContext(ctx, `SELECT report_json FROM security_reports WHERE device_id = ?`, deviceID).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return r, ErrNotFound
	}
	if err != nil {
		return r, err
	}
	return r, json.Unmarshal([]byte(raw), &r)
}

// NoteSeen remembers values and returns those that were new. On the first call
// for a device and kind everything is new to Orbit but not to the device, so
// nothing is returned.
func (s *Store) NoteSeen(ctx context.Context, deviceID, kind string, values []string) ([]string, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	var known int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(1) FROM security_seen WHERE device_id = ? AND kind = ?`, deviceID, kind).Scan(&known); err != nil {
		return nil, err
	}
	fresh := []string{}
	now := formatTime(time.Now())
	if known == 0 {
		values = append([]string{""}, values...) // marks that this kind was looked at
	}
	for _, v := range values {
		res, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO security_seen (device_id, kind, value, first_seen_at) VALUES (?, ?, ?, ?)`, deviceID, kind, v, now)
		if err != nil {
			return nil, err
		}
		if n, _ := res.RowsAffected(); n > 0 && known > 0 {
			fresh = append(fresh, v)
		}
	}
	return fresh, tx.Commit()
}

// ---------- changes ----------

const changeColumns = `id, device_id, kind, mode, status, change_json, backup_id, steps_json, checks_json, message, requested_by_user_id, requested_by_email, deadline, created_at, updated_at`

func scanChange(row interface{ Scan(...any) error }) (model.SecurityChange, error) {
	var c model.SecurityChange
	var change, steps, checks, deadline, created, updated string
	err := row.Scan(&c.ID, &c.DeviceID, &c.Kind, &c.Mode, &c.Status, &change, &c.BackupID, &steps, &checks, &c.Message, &c.UserID, &c.RequestedBy, &deadline, &created, &updated)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			err = ErrNotFound
		}
		return c, err
	}
	c.Deadline, c.CreatedAt, c.UpdatedAt = readTime(deadline), parseTime(created), parseTime(updated)
	return c, errors.Join(json.Unmarshal([]byte(change), &c.Change), json.Unmarshal([]byte(steps), &c.Steps), json.Unmarshal([]byte(checks), &c.Checks))
}

func (s *Store) CreateSecurityChange(ctx context.Context, c model.SecurityChange) (model.SecurityChange, error) {
	c.CreatedAt = time.Now().UTC()
	c.UpdatedAt = c.CreatedAt
	if c.Steps == nil {
		c.Steps = []security.Step{}
	}
	if c.Checks == nil {
		c.Checks = []model.ChangeCheck{}
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO security_changes (`+changeColumns+`) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		c.ID, c.DeviceID, c.Kind, c.Mode, c.Status, toJSON(c.Change), c.BackupID, toJSON(c.Steps), toJSON(c.Checks), c.Message, c.UserID, c.RequestedBy,
		optTime(c.Deadline), formatTime(c.CreatedAt), formatTime(c.UpdatedAt))
	return c, err
}

// UpdateSecurityChange saves the progress of a change. A finished one stays as it is.
func (s *Store) UpdateSecurityChange(ctx context.Context, c model.SecurityChange) (model.SecurityChange, error) {
	c.UpdatedAt = time.Now().UTC()
	err := affected(s.db.ExecContext(ctx, `UPDATE security_changes SET status = ?, steps_json = ?, checks_json = ?, message = ?, deadline = ?, updated_at = ?
		WHERE id = ? AND status NOT IN ('kept', 'undone', 'refused', 'failed')`,
		c.Status, toJSON(c.Steps), toJSON(c.Checks), c.Message, optTime(c.Deadline), formatTime(c.UpdatedAt), c.ID))
	return c, err
}

// MoveSecurityChange changes the status only if it is still the expected one,
// so two people cannot decide differently about the same change.
func (s *Store) MoveSecurityChange(ctx context.Context, id, from, to string) error {
	return affected(s.db.ExecContext(ctx, `UPDATE security_changes SET status = ?, updated_at = ? WHERE id = ? AND status = ?`, to, formatTime(time.Now()), id, from))
}

func (s *Store) SecurityChange(ctx context.Context, id string) (model.SecurityChange, error) {
	return scanChange(s.db.QueryRowContext(ctx, `SELECT `+changeColumns+` FROM security_changes WHERE id = ?`, id))
}

func (s *Store) SecurityChanges(ctx context.Context, deviceID string, limit int) ([]model.SecurityChange, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+changeColumns+` FROM security_changes WHERE ? = '' OR device_id = ? ORDER BY created_at DESC LIMIT ?`, deviceID, deviceID, limit)
	return scanAll(rows, err, func(r *sql.Rows) (model.SecurityChange, error) { return scanChange(r) })
}

func (s *Store) OpenSecurityChanges(ctx context.Context) ([]model.SecurityChange, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+changeColumns+` FROM security_changes WHERE status NOT IN ('kept', 'undone', 'refused', 'failed') ORDER BY created_at`)
	return scanAll(rows, err, func(r *sql.Rows) (model.SecurityChange, error) { return scanChange(r) })
}

// ---------- profiles ----------

func (s *Store) SecurityPolicies(ctx context.Context) ([]security.Policy, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, name, description, settings_json, created_at, updated_at FROM security_policies ORDER BY name`)
	stored, err := scanAll(rows, err, func(r *sql.Rows) (security.Policy, error) {
		var p security.Policy
		var settings, created, updated string
		if err := r.Scan(&p.ID, &p.Name, &p.Description, &settings, &created, &updated); err != nil {
			return p, err
		}
		p.CreatedAt, p.UpdatedAt = parseTime(created), parseTime(updated)
		return p, json.Unmarshal([]byte(settings), &p.Settings)
	})
	if err != nil {
		return nil, err
	}
	all := append(security.BuiltIn(), stored...)
	assigned, err := s.SecurityAssignments(ctx)
	if err != nil {
		return nil, err
	}
	for i := range all {
		all[i].DeviceIDs = []string{}
		for device, policy := range assigned {
			if policy == all[i].ID {
				all[i].DeviceIDs = append(all[i].DeviceIDs, device)
			}
		}
	}
	return all, nil
}

func (s *Store) SaveSecurityPolicy(ctx context.Context, p security.Policy) error {
	now := formatTime(time.Now())
	_, err := s.db.ExecContext(ctx, `INSERT INTO security_policies (id, name, description, settings_json, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET name = excluded.name, description = excluded.description, settings_json = excluded.settings_json, updated_at = excluded.updated_at`,
		p.ID, p.Name, p.Description, toJSON(p.Settings), now, now)
	return err
}

func (s *Store) DeleteSecurityPolicy(ctx context.Context, id string) error {
	if err := affected(s.db.ExecContext(ctx, `DELETE FROM security_policies WHERE id = ?`, id)); err != nil {
		return err
	}
	_, err := s.db.ExecContext(ctx, `DELETE FROM security_assignments WHERE policy_id = ?`, id)
	return err
}

// SecurityAssignments maps devices to their profile.
func (s *Store) SecurityAssignments(ctx context.Context) (map[string]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT device_id, policy_id FROM security_assignments ORDER BY device_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var d, p string
		if err := rows.Scan(&d, &p); err != nil {
			return nil, err
		}
		out[d] = p
	}
	return out, rows.Err()
}

// AssignSecurityPolicy gives a profile to exactly these devices.
func (s *Store) AssignSecurityPolicy(ctx context.Context, policyID string, deviceIDs []string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `DELETE FROM security_assignments WHERE policy_id = ?`, policyID); err != nil {
		return err
	}
	for _, id := range deviceIDs {
		if _, err := tx.ExecContext(ctx, `INSERT INTO security_assignments (device_id, policy_id, assigned_at) VALUES (?, ?, ?)
			ON CONFLICT(device_id) DO UPDATE SET policy_id = excluded.policy_id, assigned_at = excluded.assigned_at`, id, policyID, formatTime(time.Now())); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// ---------- SSH keys ----------

func (s *Store) CreateSSHKey(ctx context.Context, k model.SSHKey) error {
	if k.From == nil {
		k.From = []string{}
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO ssh_keys (id, label, public_key, fingerprint, key_type, from_json, expires_at, created_by_email, created_at) VALUES (?,?,?,?,?,?,?,?,?)`,
		k.ID, k.Label, k.PublicKey, k.Fingerprint, k.Type, toJSON(k.From), optTime(k.ExpiresAt), k.CreatedBy, formatTime(time.Now()))
	if err != nil && strings.Contains(strings.ToLower(err.Error()), "unique") {
		return ErrConflict
	}
	return err
}

func (s *Store) SSHKeys(ctx context.Context) ([]model.SSHKey, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, label, public_key, fingerprint, key_type, from_json, expires_at, revoked_at, replaced_by, created_by_email, created_at FROM ssh_keys ORDER BY created_at DESC`)
	keys, err := scanAll(rows, err, func(r *sql.Rows) (model.SSHKey, error) {
		k := model.SSHKey{Devices: []model.SSHKeyDevice{}}
		var from, expires, revoked, created string
		if err := r.Scan(&k.ID, &k.Label, &k.PublicKey, &k.Fingerprint, &k.Type, &from, &expires, &revoked, &k.ReplacedBy, &k.CreatedBy, &created); err != nil {
			return k, err
		}
		k.ExpiresAt, k.RevokedAt, k.CreatedAt = readTime(expires), readTime(revoked), parseTime(created)
		return k, json.Unmarshal([]byte(from), &k.From)
	})
	if err != nil {
		return nil, err
	}
	type pair struct {
		key string
		dev model.SSHKeyDevice
	}
	rows, err = s.db.QueryContext(ctx, `SELECT key_id, device_id, state, message, synced_at FROM ssh_key_devices ORDER BY device_id`)
	pairs, err := scanAll(rows, err, func(r *sql.Rows) (pair, error) {
		var p pair
		var synced string
		err := r.Scan(&p.key, &p.dev.DeviceID, &p.dev.State, &p.dev.Message, &synced)
		p.dev.SyncedAt = readTime(synced)
		return p, err
	})
	if err != nil {
		return nil, err
	}
	for i := range keys {
		for _, p := range pairs {
			if p.key == keys[i].ID {
				keys[i].Devices = append(keys[i].Devices, p.dev)
			}
		}
	}
	return keys, nil
}

func (s *Store) SSHKey(ctx context.Context, id string) (model.SSHKey, error) {
	keys, err := s.SSHKeys(ctx)
	if err != nil {
		return model.SSHKey{}, err
	}
	for _, k := range keys {
		if k.ID == id {
			return k, nil
		}
	}
	return model.SSHKey{}, ErrNotFound
}

// UpdateSSHKey saves label, networks and expiry.
func (s *Store) UpdateSSHKey(ctx context.Context, k model.SSHKey) error {
	return affected(s.db.ExecContext(ctx, `UPDATE ssh_keys SET label = ?, from_json = ?, expires_at = ? WHERE id = ? AND revoked_at = ''`,
		k.Label, toJSON(k.From), optTime(k.ExpiresAt), k.ID))
}

func (s *Store) RevokeSSHKey(ctx context.Context, id string) error {
	if err := affected(s.db.ExecContext(ctx, `UPDATE ssh_keys SET revoked_at = ? WHERE id = ? AND revoked_at = ''`, formatTime(time.Now()), id)); err != nil {
		return err
	}
	_, err := s.db.ExecContext(ctx, `UPDATE ssh_key_devices SET state = 'removing', message = '' WHERE key_id = ? AND state != 'removed'`, id)
	return err
}

func (s *Store) ReplaceSSHKey(ctx context.Context, oldID, newID string) error {
	return affected(s.db.ExecContext(ctx, `UPDATE ssh_keys SET replaced_by = ? WHERE id = ? AND revoked_at = ''`, newID, oldID))
}

func (s *Store) DeleteSSHKey(ctx context.Context, id string) error {
	return affected(s.db.ExecContext(ctx, `DELETE FROM ssh_keys WHERE id = ?`, id))
}

func (s *Store) SetSSHKeyDevice(ctx context.Context, keyID, deviceID, state, message string) error {
	synced := ""
	if state == "active" || state == "removed" {
		synced = formatTime(time.Now())
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO ssh_key_devices (key_id, device_id, state, message, synced_at) VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(key_id, device_id) DO UPDATE SET state = excluded.state, message = excluded.message,
			synced_at = CASE WHEN excluded.synced_at = '' THEN synced_at ELSE excluded.synced_at END`, keyID, deviceID, state, clip(message, 300), synced)
	return err
}

// ---------- access rules and users ----------

func (s *Store) AccessRules(ctx context.Context) ([]model.AccessRule, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, COALESCE(device_id, ''), COALESCE(user_id, ''), role, denied_json, created_by_email, created_at FROM access_rules ORDER BY created_at`)
	return scanAll(rows, err, func(r *sql.Rows) (model.AccessRule, error) {
		var a model.AccessRule
		var denied, created string
		if err := r.Scan(&a.ID, &a.DeviceID, &a.UserID, &a.Role, &denied, &a.CreatedBy, &created); err != nil {
			return a, err
		}
		a.CreatedAt = parseTime(created)
		return a, json.Unmarshal([]byte(denied), &a.Denied)
	})
}

func nullable(v string) any {
	if v == "" {
		return nil
	}
	return v
}

func (s *Store) CreateAccessRule(ctx context.Context, a model.AccessRule) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO access_rules (id, device_id, user_id, role, denied_json, created_by_email, created_at) VALUES (?,?,?,?,?,?,?)`,
		a.ID, nullable(a.DeviceID), nullable(a.UserID), string(a.Role), toJSON(a.Denied), a.CreatedBy, formatTime(time.Now()))
	return err
}

func (s *Store) DeleteAccessRule(ctx context.Context, id string) error {
	return affected(s.db.ExecContext(ctx, `DELETE FROM access_rules WHERE id = ?`, id))
}

func (s *Store) GetUser(ctx context.Context, id string) (model.User, error) {
	users, err := s.ListUsers(ctx)
	if err != nil {
		return model.User{}, err
	}
	for _, u := range users {
		if u.ID == id {
			return u, nil
		}
	}
	return model.User{}, ErrNotFound
}

// ErrLastAdmin protects the last account that can manage Orbit.
var ErrLastAdmin = errors.New("the last active administrator cannot be removed, disabled or demoted")

// ChangeUser applies a change to a user and refuses to leave Orbit without an
// active administrator. Role and status changes sign the user out everywhere.
func (s *Store) ChangeUser(ctx context.Context, id string, change func(tx *sql.Tx) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := change(tx); err != nil {
		return err
	}
	var admins int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(1) FROM users WHERE role = 'admin' AND disabled_at = ''`).Scan(&admins); err != nil {
		return err
	}
	if admins == 0 {
		return ErrLastAdmin
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM sessions WHERE user_id = ?`, id); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) SetUserRole(ctx context.Context, id string, role model.Role) error {
	return s.ChangeUser(ctx, id, func(tx *sql.Tx) error {
		return affected(tx.ExecContext(ctx, `UPDATE users SET role = ?, updated_at = ? WHERE id = ?`, string(role), formatTime(time.Now()), id))
	})
}

func (s *Store) SetUserDisabled(ctx context.Context, id string, disabled bool) error {
	at := ""
	if disabled {
		at = formatTime(time.Now())
	}
	return s.ChangeUser(ctx, id, func(tx *sql.Tx) error {
		return affected(tx.ExecContext(ctx, `UPDATE users SET disabled_at = ?, updated_at = ? WHERE id = ?`, at, formatTime(time.Now()), id))
	})
}

func (s *Store) DeleteUser(ctx context.Context, id string) error {
	return s.ChangeUser(ctx, id, func(tx *sql.Tx) error {
		// What the person set up to run by itself stops, until somebody turns it on again.
		if _, err := tx.ExecContext(ctx, `UPDATE workflows SET enabled = 0 WHERE created_by_user_id = ? AND (schedule_kind != 'manual' OR trigger_json != '')`, id); err != nil {
			return err
		}
		return affected(tx.ExecContext(ctx, `DELETE FROM users WHERE id = ?`, id))
	})
}

// SetUserPassword also signs the user out everywhere.
func (s *Store) SetUserPassword(ctx context.Context, id, hash string) error {
	return s.ChangeUser(ctx, id, func(tx *sql.Tx) error {
		return affected(tx.ExecContext(ctx, `UPDATE users SET password_hash = ?, updated_at = ? WHERE id = ?`, hash, formatTime(time.Now()), id))
	})
}

// WasSeen reports whether a value was ever noted for a device.
func (s *Store) WasSeen(ctx context.Context, deviceID, kind, value string) (bool, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(1) FROM security_seen WHERE device_id = ? AND kind = ? AND value = ?`, deviceID, kind, value).Scan(&n)
	return n > 0, err
}

// TrustHostKey remembers the first SSH host key seen at an address of a device
// and reports whether this one is the same. accept replaces the known key.
func (s *Store) TrustHostKey(ctx context.Context, deviceID, address, fingerprint, accept string) (bool, error) {
	kind := "host_key:" + address
	if fingerprint == accept {
		if _, err := s.db.ExecContext(ctx, `DELETE FROM security_seen WHERE device_id = ? AND kind = ?`, deviceID, kind); err != nil {
			return false, err
		}
	}
	if _, err := s.db.ExecContext(ctx, `
		INSERT INTO security_seen (device_id, kind, value, first_seen_at)
		SELECT ?, ?, ?, ? WHERE NOT EXISTS (SELECT 1 FROM security_seen WHERE device_id = ? AND kind = ?)
	`, deviceID, kind, fingerprint, formatTime(time.Now()), deviceID, kind); err != nil {
		return false, err
	}
	return s.WasSeen(ctx, deviceID, kind, fingerprint)
}

// NoteSSHKeyProblem says why a device does not have the wanted state yet.
func (s *Store) NoteSSHKeyProblem(ctx context.Context, keyID, deviceID, message string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE ssh_key_devices SET message = ? WHERE key_id = ? AND device_id = ?`, clip(message, 300), keyID, deviceID)
	return err
}

package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/vctr/compute-hub/services/core/internal/auth"
	"github.com/vctr/compute-hub/services/core/internal/model"
)

// ServiceBlueprint is what a service account wants to run. Spec is in the form of
// the Service API.
type ServiceBlueprint struct {
	ID, AccountID, Name, Version string
	Spec                         json.RawMessage
	Status, Note, DecidedBy      string
	DecidedAt                    *time.Time
	CreatedAt                    time.Time
}

type ServiceRegistry struct {
	DeviceID, Host, Username, AccountID string
}

func (s *Store) ServiceAPIEnabled(ctx context.Context) (on bool, err error) {
	err = s.db.QueryRowContext(ctx, `SELECT enabled FROM service_api WHERE id = 1`).Scan(&on)
	return on, err
}

func (s *Store) SetServiceAPIEnabled(ctx context.Context, on bool) error {
	_, err := s.db.ExecContext(ctx, `UPDATE service_api SET enabled = ? WHERE id = 1`, on)
	return err
}

// ---------- accounts ----------

const serviceAccountColumns = `a.id, a.name, COALESCE(a.sponsor_id, ''), a.disabled, a.scopes_json, a.networks_json, a.devices_json, a.quota_json, a.created_at, a.updated_at`

func scanServiceAccount(scan func(...any) error, more ...any) (a model.ServiceAccount, err error) {
	var scopes, networks, devices, quota, created, updated string
	if err := scan(append([]any{&a.ID, &a.Name, &a.SponsorID, &a.Disabled, &scopes, &networks, &devices, &quota, &created, &updated}, more...)...); err != nil {
		return a, err
	}
	a.CreatedAt, a.UpdatedAt = parseTime(created), parseTime(updated)
	return a, errors.Join(json.Unmarshal([]byte(scopes), &a.Scopes), json.Unmarshal([]byte(networks), &a.Networks),
		json.Unmarshal([]byte(devices), &a.Devices), json.Unmarshal([]byte(quota), &a.Quota))
}

func (s *Store) ListServiceAccounts(ctx context.Context) ([]model.ServiceAccount, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+serviceAccountColumns+` FROM service_accounts a ORDER BY a.name COLLATE NOCASE`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.ServiceAccount{}
	for rows.Next() {
		a, err := scanServiceAccount(rows.Scan)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func (s *Store) GetServiceAccount(ctx context.Context, id string) (model.ServiceAccount, error) {
	a, err := scanServiceAccount(s.db.QueryRowContext(ctx, `SELECT `+serviceAccountColumns+` FROM service_accounts a WHERE a.id = ?`, id).Scan)
	if errors.Is(err, sql.ErrNoRows) {
		return a, ErrNotFound
	}
	return a, err
}

// SaveServiceAccount creates an account, or replaces the settings of one that exists.
func (s *Store) SaveServiceAccount(ctx context.Context, a model.ServiceAccount, exists bool) error {
	scopes, _ := json.Marshal(a.Scopes)
	networks, _ := json.Marshal(a.Networks)
	devices, _ := json.Marshal(a.Devices)
	quota, err := json.Marshal(a.Quota)
	if err != nil {
		return err
	}
	if !exists {
		_, err := s.db.ExecContext(ctx, `INSERT INTO service_accounts (id, name, sponsor_id, disabled, scopes_json, networks_json, devices_json, quota_json, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, a.ID, a.Name, a.SponsorID, a.Disabled, string(scopes), string(networks), string(devices), string(quota), formatTime(a.CreatedAt), formatTime(a.UpdatedAt))
		return err
	}
	return affected(s.db.ExecContext(ctx, `UPDATE service_accounts SET name = ?, sponsor_id = ?, disabled = ?, scopes_json = ?, networks_json = ?, devices_json = ?, quota_json = ?, updated_at = ? WHERE id = ?`,
		a.Name, a.SponsorID, a.Disabled, string(scopes), string(networks), string(devices), string(quota), formatTime(a.UpdatedAt), a.ID))
}

func (s *Store) DisableServiceAccount(ctx context.Context, id string) error {
	return affected(s.db.ExecContext(ctx, `UPDATE service_accounts SET disabled = 1, updated_at = ? WHERE id = ?`, formatTime(time.Now()), id))
}

// DeleteServiceAccount hands its workloads over to the people who use Orbit.
func (s *Store) DeleteServiceAccount(ctx context.Context, id string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `UPDATE workloads SET service_account_id = NULL, reference = '', blueprint_id = '', blueprint_before = '' WHERE service_account_id = ?`, id); err != nil {
		return err
	}
	if err := affected(tx.ExecContext(ctx, `DELETE FROM service_accounts WHERE id = ?`, id)); err != nil {
		return err
	}
	return tx.Commit()
}

// ---------- credentials ----------

func (s *Store) CreateServiceCredential(ctx context.Context, accountID, label, createdBy string, expires time.Time) (model.ServiceCredential, string, error) {
	raw, hash, prefix, err := auth.GenerateToken("chv_", 32)
	if err != nil {
		return model.ServiceCredential{}, "", err
	}
	c := model.ServiceCredential{ID: auth.GenerateID("cred"), AccountID: accountID, Label: label, Prefix: prefix, ExpiresAt: expires.UTC(), CreatedBy: createdBy, CreatedAt: time.Now().UTC()}
	_, err = s.db.ExecContext(ctx, `INSERT INTO service_credentials (id, service_account_id, label, token_hash, token_prefix, expires_at, created_by, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		c.ID, accountID, label, hash, prefix, formatTime(c.ExpiresAt), createdBy, formatTime(c.CreatedAt))
	return c, raw, err
}

func (s *Store) ListServiceCredentials(ctx context.Context) ([]model.ServiceCredential, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, service_account_id, label, token_prefix, expires_at, last_used_at, revoked_at, created_by, created_at FROM service_credentials ORDER BY created_at DESC, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.ServiceCredential{}
	for rows.Next() {
		var c model.ServiceCredential
		var expires, created string
		var used, revoked sql.NullString
		if err := rows.Scan(&c.ID, &c.AccountID, &c.Label, &c.Prefix, &expires, &used, &revoked, &c.CreatedBy, &created); err != nil {
			return nil, err
		}
		c.ExpiresAt, c.CreatedAt, c.LastUsedAt, c.RevokedAt = parseTime(expires), parseTime(created), parseNullTime(used), parseNullTime(revoked)
		out = append(out, c)
	}
	return out, rows.Err()
}

func (s *Store) RevokeServiceCredential(ctx context.Context, accountID, id string) error {
	return affected(s.db.ExecContext(ctx, `UPDATE service_credentials SET revoked_at = ? WHERE id = ? AND service_account_id = ? AND revoked_at IS NULL`, formatTime(time.Now()), id, accountID))
}

// AuthenticateService finds the account of a credential that is neither revoked
// nor expired. Whether the account may do something is up to the caller.
func (s *Store) AuthenticateService(ctx context.Context, tokenHash string) (model.ServiceAccount, model.ServiceCredential, error) {
	var c model.ServiceCredential
	var expires string
	var used, revoked sql.NullString
	a, err := scanServiceAccount(s.db.QueryRowContext(ctx, `SELECT `+serviceAccountColumns+`, c.id, c.token_prefix, c.expires_at, c.last_used_at, c.revoked_at
		FROM service_credentials c JOIN service_accounts a ON a.id = c.service_account_id WHERE c.token_hash = ?`, tokenHash).Scan,
		&c.ID, &c.Prefix, &expires, &used, &revoked)
	if errors.Is(err, sql.ErrNoRows) {
		return a, c, ErrNotFound
	}
	if err != nil {
		return a, c, err
	}
	now := time.Now().UTC()
	c.AccountID, c.ExpiresAt, c.LastUsedAt = a.ID, parseTime(expires), parseNullTime(used)
	if revoked.Valid || !now.Before(c.ExpiresAt) {
		return model.ServiceAccount{}, c, ErrNotFound
	}
	if c.LastUsedAt == nil || now.Sub(*c.LastUsedAt) > time.Minute {
		_, _ = s.db.ExecContext(ctx, `UPDATE service_credentials SET last_used_at = ? WHERE id = ?`, formatTime(now), c.ID)
	}
	return a, c, nil
}

// ---------- blueprints ----------

func (s *Store) CreateServiceBlueprint(ctx context.Context, b ServiceBlueprint) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO service_blueprints (id, service_account_id, name, version, spec_json, status, created_at) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		b.ID, b.AccountID, b.Name, b.Version, string(b.Spec), b.Status, formatTime(b.CreatedAt))
	return err
}

// ListServiceBlueprints returns those of one account, or all without one, newest first.
func (s *Store) ListServiceBlueprints(ctx context.Context, accountID string) ([]ServiceBlueprint, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, service_account_id, name, version, spec_json, status, note, decided_by, decided_at, created_at
		FROM service_blueprints WHERE ? IN ('', service_account_id) ORDER BY created_at DESC, id DESC`, accountID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ServiceBlueprint{}
	for rows.Next() {
		var b ServiceBlueprint
		var spec, created string
		var decided sql.NullString
		if err := rows.Scan(&b.ID, &b.AccountID, &b.Name, &b.Version, &spec, &b.Status, &b.Note, &b.DecidedBy, &decided, &created); err != nil {
			return nil, err
		}
		b.Spec, b.CreatedAt, b.DecidedAt = json.RawMessage(spec), parseTime(created), parseNullTime(decided)
		out = append(out, b)
	}
	return out, rows.Err()
}

// DecideServiceBlueprint changes the status, if it still is what the person saw.
func (s *Store) DecideServiceBlueprint(ctx context.Context, id, from, to, note, by string) error {
	return affected(s.db.ExecContext(ctx, `UPDATE service_blueprints SET status = ?, note = ?, decided_by = ?, decided_at = ? WHERE id = ? AND status = ?`,
		to, note, by, formatTime(time.Now()), id, from))
}

func (s *Store) DeleteServiceBlueprint(ctx context.Context, accountID, id string) error {
	return affected(s.db.ExecContext(ctx, `DELETE FROM service_blueprints WHERE id = ? AND service_account_id = ?`, id, accountID))
}

// ---------- registry logins ----------

func (s *Store) ServiceRegistries(ctx context.Context, deviceID string) ([]ServiceRegistry, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT device_id, host, username, service_account_id FROM service_registries WHERE device_id = ? ORDER BY host`, deviceID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ServiceRegistry{}
	for rows.Next() {
		var r ServiceRegistry
		if err := rows.Scan(&r.DeviceID, &r.Host, &r.Username, &r.AccountID); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// SetServiceRegistry notes whose login a device has; without an account it
// belongs to the people who use Orbit, or is gone.
func (s *Store) SetServiceRegistry(ctx context.Context, r ServiceRegistry) error {
	if r.AccountID == "" {
		_, err := s.db.ExecContext(ctx, `DELETE FROM service_registries WHERE device_id = ? AND host = ?`, r.DeviceID, r.Host)
		return err
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO service_registries (device_id, host, username, service_account_id) VALUES (?, ?, ?, ?)
		ON CONFLICT(device_id, host) DO UPDATE SET username = excluded.username, service_account_id = excluded.service_account_id`, r.DeviceID, r.Host, r.Username, r.AccountID)
	return err
}

// ---------- events ----------

// ServiceEvents returns audit entries about an account after an id, oldest first.
func (s *Store) ServiceEvents(ctx context.Context, accountID string, after int64, actions []string, limit int) ([]model.AuditLog, error) {
	args := []any{accountID, after}
	for _, a := range actions {
		args = append(args, a)
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id, actor_type, device_id, action, resource_id, outcome, details_json, created_at FROM audit_logs
		WHERE service_account_id = ? AND id > ? AND action IN (?`+strings.Repeat(", ?", len(actions)-1)+`) ORDER BY id LIMIT ?`, append(args, limit)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.AuditLog{}
	for rows.Next() {
		var a model.AuditLog
		var details, created string
		if err := rows.Scan(&a.ID, &a.ActorType, &a.DeviceID, &a.Action, &a.ResourceID, &a.Outcome, &details, &created); err != nil {
			return nil, err
		}
		a.Details, a.CreatedAt = json.RawMessage(details), parseTime(created)
		out = append(out, a)
	}
	return out, rows.Err()
}

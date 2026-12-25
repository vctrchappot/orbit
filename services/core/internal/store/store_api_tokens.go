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

func (s *Store) CreateAPIToken(ctx context.Context, name, userID string, role model.Role, scopes []string, expiresAt *time.Time) (model.APIToken, string, error) {
	raw, hash, prefix, err := auth.GenerateToken("chm_", 32)
	if err != nil {
		return model.APIToken{}, "", err
	}
	now := time.Now().UTC()
	id := auth.GenerateID("tok")
	scopesJSON, _ := json.Marshal(scopes)
	var exp any
	if expiresAt != nil {
		exp = formatTime(*expiresAt)
	}
	_, err = s.db.ExecContext(ctx, `
		INSERT INTO api_tokens (id, name, token_hash, token_prefix, user_id, role, scopes_json, expires_at, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, id, strings.TrimSpace(name), hash, prefix, userID, string(role), string(scopesJSON), exp, formatTime(now))
	if err != nil {
		return model.APIToken{}, "", err
	}
	tok, err := s.GetAPIToken(ctx, id)
	return tok, raw, err
}

func (s *Store) GetAPIToken(ctx context.Context, id string) (model.APIToken, error) {
	row := s.db.QueryRowContext(ctx, `
		SELECT id, name, token_prefix, user_id, role, scopes_json, expires_at, last_used_at, revoked_at, created_at
		FROM api_tokens WHERE id = ?
	`, id)
	tok, err := scanAPIToken(row)
	if errors.Is(err, sql.ErrNoRows) {
		return model.APIToken{}, ErrNotFound
	}
	return tok, err
}

func (s *Store) ListAPITokens(ctx context.Context) ([]model.APIToken, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, name, token_prefix, user_id, role, scopes_json, expires_at, last_used_at, revoked_at, created_at
		FROM api_tokens ORDER BY created_at DESC LIMIT 100
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.APIToken{}
	for rows.Next() {
		tok, err := scanAPIToken(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, tok)
	}
	return out, rows.Err()
}

func (s *Store) RevokeAPIToken(ctx context.Context, id string) error {
	res, err := s.db.ExecContext(ctx, `
		UPDATE api_tokens SET revoked_at = ? WHERE id = ? AND revoked_at IS NULL
	`, formatTime(time.Now().UTC()), id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// AuthenticateAPIToken resolves a valid, non-revoked, non-expired token hash to its owning user & token record.
func (s *Store) AuthenticateAPIToken(ctx context.Context, tokenHash string) (model.User, model.APIToken, error) {
	var u model.User
	var uRole, uCreated, uUpdated string
	var uLastLogin sql.NullString

	var t model.APIToken
	var tRole, scopesJSON, tCreated string
	var expAt, lastUsed, revokedAt sql.NullString

	err := s.db.QueryRowContext(ctx, `
		SELECT u.id, u.email, u.name, u.role, u.created_at, u.updated_at, u.last_login_at,
		       t.id, t.name, t.token_prefix, t.user_id, t.role, t.scopes_json,
		       t.expires_at, t.last_used_at, t.revoked_at, t.created_at
		FROM api_tokens t
		JOIN users u ON u.id = t.user_id
		WHERE t.token_hash = ? AND u.disabled_at = ''
	`, tokenHash).Scan(
		&u.ID, &u.Email, &u.Name, &uRole, &uCreated, &uUpdated, &uLastLogin,
		&t.ID, &t.Name, &t.TokenPrefix, &t.UserID, &tRole, &scopesJSON,
		&expAt, &lastUsed, &revokedAt, &tCreated,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return model.User{}, model.APIToken{}, ErrNotFound
	}
	if err != nil {
		return model.User{}, model.APIToken{}, err
	}
	if revokedAt.Valid && revokedAt.String != "" {
		return model.User{}, model.APIToken{}, ErrNotFound
	}
	if exp := parseNullTime(expAt); exp != nil && time.Now().UTC().After(*exp) {
		return model.User{}, model.APIToken{}, ErrNotFound
	}

	u.Role = model.Role(tRole) // Effective role capped to the token's own role!
	if model.Role(uRole).Level() < u.Role.Level() {
		u.Role = model.Role(uRole)
	}
	u.CreatedAt = parseTime(uCreated)
	u.UpdatedAt = parseTime(uUpdated)
	u.LastLoginAt = parseNullTime(uLastLogin)

	t.Role = model.Role(tRole)
	_ = json.Unmarshal([]byte(scopesJSON), &t.Scopes)
	if t.Scopes == nil {
		t.Scopes = []string{}
	}
	t.ExpiresAt = parseNullTime(expAt)
	t.LastUsedAt = parseNullTime(lastUsed)
	t.RevokedAt = parseNullTime(revokedAt)
	t.CreatedAt = parseTime(tCreated)

	_, _ = s.db.ExecContext(ctx, `UPDATE api_tokens SET last_used_at = ? WHERE id = ?`, formatTime(time.Now().UTC()), t.ID)
	return u, t, nil
}

func scanAPIToken(scanner interface{ Scan(dest ...any) error }) (model.APIToken, error) {
	var t model.APIToken
	var role, scopesJSON, createdAt string
	var expAt, lastUsed, revokedAt sql.NullString
	err := scanner.Scan(
		&t.ID, &t.Name, &t.TokenPrefix, &t.UserID, &role, &scopesJSON,
		&expAt, &lastUsed, &revokedAt, &createdAt,
	)
	if err != nil {
		return model.APIToken{}, err
	}
	t.Role = model.Role(role)
	_ = json.Unmarshal([]byte(scopesJSON), &t.Scopes)
	if t.Scopes == nil {
		t.Scopes = []string{}
	}
	t.ExpiresAt = parseNullTime(expAt)
	t.LastUsedAt = parseNullTime(lastUsed)
	t.RevokedAt = parseNullTime(revokedAt)
	t.CreatedAt = parseTime(createdAt)
	return t, nil
}

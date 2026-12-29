package store

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/vctr/compute-hub/services/core/internal/workloads"
)

// OwnTemplate is an application that an administrator saved to install it again.
type OwnTemplate struct {
	ID          string                `json:"id"`
	Name        string                `json:"name"`
	Description string                `json:"description"`
	Containers  []workloads.Container `json:"containers"`
	Access      []workloads.Way       `json:"access"`
	CreatedBy   string                `json:"created_by"`
	CreatedAt   time.Time             `json:"created_at"`
	UpdatedAt   time.Time             `json:"updated_at"`
}

func (s *Store) ListOwnTemplates(ctx context.Context) ([]OwnTemplate, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, name, description, containers_json, access_json, created_by, created_at, updated_at
		FROM workload_templates ORDER BY name COLLATE NOCASE, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []OwnTemplate{}
	for rows.Next() {
		var t OwnTemplate
		var containers, access, created, updated string
		if err := rows.Scan(&t.ID, &t.Name, &t.Description, &containers, &access, &t.CreatedBy, &created, &updated); err != nil {
			return nil, err
		}
		if err := errors.Join(json.Unmarshal([]byte(containers), &t.Containers), json.Unmarshal([]byte(access), &t.Access)); err != nil {
			return nil, err
		}
		t.CreatedAt, t.UpdatedAt = parseTime(created), parseTime(updated)
		out = append(out, t)
	}
	return out, rows.Err()
}

// SaveOwnTemplate creates a template, or replaces the settings of one that exists.
func (s *Store) SaveOwnTemplate(ctx context.Context, t OwnTemplate, exists bool) error {
	containers, err := json.Marshal(t.Containers)
	if err != nil {
		return err
	}
	access, err := json.Marshal(t.Access)
	if err != nil {
		return err
	}
	if !exists {
		_, err = s.db.ExecContext(ctx, `INSERT INTO workload_templates (id, name, description, containers_json, access_json, created_by, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, t.ID, t.Name, t.Description, string(containers), string(access), t.CreatedBy, formatTime(t.CreatedAt), formatTime(t.UpdatedAt))
		return err
	}
	return s.oneTemplate(ctx, `UPDATE workload_templates SET name = ?, description = ?, containers_json = ?, access_json = ?, updated_at = ? WHERE id = ?`,
		t.Name, t.Description, string(containers), string(access), formatTime(t.UpdatedAt), t.ID)
}

func (s *Store) DeleteOwnTemplate(ctx context.Context, id string) error {
	return s.oneTemplate(ctx, `DELETE FROM workload_templates WHERE id = ?`, id)
}

func (s *Store) oneTemplate(ctx context.Context, query string, args ...any) error {
	res, err := s.db.ExecContext(ctx, query, args...)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

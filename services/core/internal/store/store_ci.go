package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/vctr/compute-hub/services/core/internal/model"
)

const (
	ciLogLines = 5000 // per runner
	ciKeepJobs = 200
)

// CINode is the server-side setting of one device.
type CINode struct {
	Enabled bool
	Primary *bool
	WokenAt *time.Time
}

func (s *Store) CINodes(ctx context.Context) (map[string]CINode, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT device_id, enabled, primary_node, woken_at FROM ci_nodes`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]CINode{}
	for rows.Next() {
		var id string
		var n CINode
		var primary sql.NullBool
		var woken sql.NullString
		if err := rows.Scan(&id, &n.Enabled, &primary, &woken); err != nil {
			return nil, err
		}
		if primary.Valid {
			n.Primary = &primary.Bool
		}
		n.WokenAt = parseNullTime(woken)
		out[id] = n
	}
	return out, rows.Err()
}

func (s *Store) SetCINode(ctx context.Context, deviceID string, enabled bool, primary *bool) error {
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO ci_nodes (device_id, enabled, primary_node) VALUES (?, ?, ?)
		ON CONFLICT(device_id) DO UPDATE SET enabled = excluded.enabled, primary_node = excluded.primary_node`,
		deviceID, enabled, primary)
	return err
}

// SetCIWoken records that Orbit woke a device for CI, or clears it.
func (s *Store) SetCIWoken(ctx context.Context, deviceID string, at *time.Time) error {
	var v any
	if at != nil {
		v = formatTime(*at)
	}
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO ci_nodes (device_id, woken_at) VALUES (?, ?)
		ON CONFLICT(device_id) DO UPDATE SET woken_at = excluded.woken_at`, deviceID, v)
	return err
}

func (s *Store) UpsertCIJob(ctx context.Context, j model.CIJob) error {
	labels, _ := json.Marshal(j.Labels)
	now := formatTime(time.Now().UTC())
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO ci_jobs (id, repo, run_id, name, workflow, branch, url, labels, status, conclusion, runner_name, note, queued_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET status = excluded.status, conclusion = excluded.conclusion,
			runner_name = excluded.runner_name, note = excluded.note, updated_at = excluded.updated_at`,
		j.ID, j.Repo, j.RunID, j.Name, j.Workflow, j.Branch, j.URL, string(labels), j.Status, j.Conclusion,
		j.RunnerName, j.Note, formatTime(j.QueuedAt), now)
	return err
}

// CIJobs returns unfinished jobs, oldest first, then the latest finished ones.
func (s *Store) CIJobs(ctx context.Context, finished int) ([]model.CIJob, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, repo, run_id, name, workflow, branch, url, labels, status, conclusion, runner_name, note, queued_at, updated_at
		FROM ci_jobs WHERE status != 'completed'
		   OR id IN (SELECT id FROM ci_jobs WHERE status = 'completed' ORDER BY updated_at DESC LIMIT ?)
		ORDER BY status = 'completed', CASE WHEN status = 'completed' THEN '' ELSE queued_at END, updated_at DESC`, finished)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.CIJob{}
	for rows.Next() {
		var j model.CIJob
		var labels, queued, updated string
		if err := rows.Scan(&j.ID, &j.Repo, &j.RunID, &j.Name, &j.Workflow, &j.Branch, &j.URL, &labels,
			&j.Status, &j.Conclusion, &j.RunnerName, &j.Note, &queued, &updated); err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(labels), &j.Labels)
		j.QueuedAt, j.UpdatedAt = parseTime(queued), parseTime(updated)
		out = append(out, j)
	}
	return out, rows.Err()
}

func (s *Store) CreateCIRunner(ctx context.Context, r model.CIRunner) error {
	labels, _ := json.Marshal(r.Labels)
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO ci_runners (name, device_id, github_id, repo, labels, cpus, memory_mb, status, message, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		r.Name, r.DeviceID, r.GitHubID, r.Repo, string(labels), r.CPUs, r.MemoryMB, r.Status, r.Message, formatTime(r.CreatedAt))
	return err
}

// SetCIRunner changes the state of a runner that has not finished yet.
func (s *Store) SetCIRunner(ctx context.Context, name, status, message string) (bool, error) {
	var finished any
	if status == "done" || status == "failed" {
		finished = formatTime(time.Now().UTC())
	}
	res, err := s.db.ExecContext(ctx, `
		UPDATE ci_runners SET status = ?, message = ?, finished_at = ?
		WHERE name = ? AND status IN ('starting', 'running')`, status, message, finished, name)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n == 1, nil
}

const ciRunnerColumns = `name, device_id, github_id, repo, labels, cpus, memory_mb, status, message, created_at, finished_at`

func scanCIRunner(row interface{ Scan(...any) error }) (model.CIRunner, error) {
	var r model.CIRunner
	var labels, created string
	var finished sql.NullString
	err := row.Scan(&r.Name, &r.DeviceID, &r.GitHubID, &r.Repo, &labels, &r.CPUs, &r.MemoryMB, &r.Status, &r.Message, &created, &finished)
	if err != nil {
		return r, err
	}
	_ = json.Unmarshal([]byte(labels), &r.Labels)
	r.CreatedAt, r.FinishedAt = parseTime(created), parseNullTime(finished)
	return r, nil
}

func (s *Store) CIRunner(ctx context.Context, name string) (model.CIRunner, error) {
	r, err := scanCIRunner(s.db.QueryRowContext(ctx, `SELECT `+ciRunnerColumns+` FROM ci_runners WHERE name = ?`, name))
	if errors.Is(err, sql.ErrNoRows) {
		return r, ErrNotFound
	}
	return r, err
}

// CIRunners returns active runners and the latest finished ones.
func (s *Store) CIRunners(ctx context.Context, finished int) ([]model.CIRunner, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT `+ciRunnerColumns+` FROM ci_runners WHERE status IN ('starting', 'running')
		   OR name IN (SELECT name FROM ci_runners WHERE status IN ('done', 'failed') ORDER BY created_at DESC LIMIT ?)
		ORDER BY created_at DESC`, finished)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.CIRunner{}
	for rows.Next() {
		r, err := scanCIRunner(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// AppendCILog stores lines up to the per-runner cap and returns how many fitted.
func (s *Store) AppendCILog(ctx context.Context, runner string, lines []string) (int, error) {
	var next int
	if err := s.db.QueryRowContext(ctx, `SELECT COALESCE(MAX(seq), 0) FROM ci_logs WHERE runner = ?`, runner).Scan(&next); err != nil {
		return 0, err
	}
	kept := 0
	for _, line := range lines {
		if next >= ciLogLines {
			break
		}
		next++
		if next == ciLogLines {
			line = "… log truncated, the full log is on GitHub"
		}
		if _, err := s.db.ExecContext(ctx, `INSERT INTO ci_logs (runner, seq, line) VALUES (?, ?, ?)`, runner, next, line); err != nil {
			return kept, err
		}
		kept++
	}
	return kept, nil
}

func (s *Store) CILog(ctx context.Context, runner string) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT line FROM ci_logs WHERE runner = ? ORDER BY seq`, runner)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			return nil, err
		}
		out = append(out, line)
	}
	return out, rows.Err()
}

// PruneCI keeps the history small: the control plane's disk matters more.
func (s *Store) PruneCI(ctx context.Context) error {
	if _, err := s.db.ExecContext(ctx, `DELETE FROM ci_jobs WHERE status = 'completed' AND id NOT IN
		(SELECT id FROM ci_jobs WHERE status = 'completed' ORDER BY updated_at DESC LIMIT ?)`, ciKeepJobs); err != nil {
		return err
	}
	_, err := s.db.ExecContext(ctx, `DELETE FROM ci_runners WHERE status IN ('done', 'failed') AND name NOT IN
		(SELECT name FROM ci_runners WHERE status IN ('done', 'failed') ORDER BY created_at DESC LIMIT ?)`, ciKeepJobs/4)
	return err
}

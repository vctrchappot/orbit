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

// ---------- Workflows ----------

type CreateWorkflowInput struct {
	Name                    string
	Description             string
	Enabled                 bool
	Steps                   []model.WorkflowStep
	ScheduleKind            string
	ScheduleIntervalMinutes *int
	NextRunAt               *time.Time
	CreatedByUserID         *string
	Trigger                 *model.Trigger
	Conditions              *model.Conditions
}

type UpdateWorkflowInput struct {
	Name                    *string
	Description             *string
	Enabled                 *bool
	Steps                   *[]model.WorkflowStep
	ScheduleKind            *string
	ScheduleIntervalMinutes *int
	NextRunAt               *time.Time
	ClearNextRun            bool
	// SetAutomation replaces Trigger and Conditions, nil meaning none.
	SetAutomation bool
	Trigger       *model.Trigger
	Conditions    *model.Conditions
}

func jsonColumn[T any](v *T) string {
	if v == nil {
		return ""
	}
	b, err := json.Marshal(v)
	if err != nil {
		return ""
	}
	return string(b)
}

func parseColumn[T any](s string) *T {
	if s == "" {
		return nil
	}
	v := new(T)
	if json.Unmarshal([]byte(s), v) != nil {
		return nil
	}
	return v
}

func (s *Store) CreateWorkflow(ctx context.Context, in CreateWorkflowInput) (model.Workflow, error) {
	now := time.Now().UTC()
	id := auth.GenerateID("wfl")
	stepsJSON, err := json.Marshal(in.Steps)
	if err != nil {
		return model.Workflow{}, err
	}
	enabled := 0
	if in.Enabled {
		enabled = 1
	}
	schedKind := in.ScheduleKind
	if schedKind == "" {
		schedKind = "manual"
	}
	var interval any
	if in.ScheduleIntervalMinutes != nil {
		interval = *in.ScheduleIntervalMinutes
	}
	var nextRun any
	if in.NextRunAt != nil {
		nextRun = formatTime(*in.NextRunAt)
	}
	_, err = s.db.ExecContext(ctx, `
		INSERT INTO workflows (
			id, name, description, enabled, steps_json, schedule_kind,
			schedule_interval_minutes, next_run_at, created_by_user_id, created_at, updated_at,
			trigger_json, conditions_json
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, id, strings.TrimSpace(in.Name), strings.TrimSpace(in.Description), enabled,
		string(stepsJSON), schedKind, interval, nextRun, in.CreatedByUserID,
		formatTime(now), formatTime(now), jsonColumn(in.Trigger), jsonColumn(in.Conditions))
	if err != nil {
		return model.Workflow{}, err
	}
	return s.GetWorkflow(ctx, id)
}

func (s *Store) GetWorkflow(ctx context.Context, id string) (model.Workflow, error) {
	row := s.db.QueryRowContext(ctx, `
		SELECT id, name, description, enabled, steps_json, schedule_kind,
		       schedule_interval_minutes, next_run_at, last_run_at,
		       created_by_user_id, created_at, updated_at, trigger_json, conditions_json
		FROM workflows WHERE id = ?
	`, id)
	wf, err := scanWorkflow(row)
	if errors.Is(err, sql.ErrNoRows) {
		return model.Workflow{}, ErrNotFound
	}
	return wf, err
}

func (s *Store) ListWorkflows(ctx context.Context) ([]model.Workflow, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, name, description, enabled, steps_json, schedule_kind,
		       schedule_interval_minutes, next_run_at, last_run_at,
		       created_by_user_id, created_at, updated_at, trigger_json, conditions_json
		FROM workflows ORDER BY enabled DESC, name ASC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.Workflow{}
	for rows.Next() {
		wf, err := scanWorkflow(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, wf)
	}
	return out, rows.Err()
}

func (s *Store) UpdateWorkflow(ctx context.Context, id string, in UpdateWorkflowInput) (model.Workflow, error) {
	cur, err := s.GetWorkflow(ctx, id)
	if err != nil {
		return model.Workflow{}, err
	}
	if in.Name != nil {
		cur.Name = strings.TrimSpace(*in.Name)
	}
	if in.Description != nil {
		cur.Description = strings.TrimSpace(*in.Description)
	}
	if in.Enabled != nil {
		cur.Enabled = *in.Enabled
	}
	if in.Steps != nil {
		cur.Steps = *in.Steps
	}
	if in.ScheduleKind != nil {
		cur.ScheduleKind = *in.ScheduleKind
	}
	if in.ScheduleIntervalMinutes != nil {
		cur.ScheduleIntervalMinutes = in.ScheduleIntervalMinutes
	}
	if cur.ScheduleKind == "manual" {
		cur.ScheduleIntervalMinutes = nil
		cur.NextRunAt = nil
	}
	if in.SetAutomation {
		cur.Trigger, cur.Conditions = in.Trigger, in.Conditions
	}
	if in.ClearNextRun {
		cur.NextRunAt = nil
	} else if in.NextRunAt != nil {
		cur.NextRunAt = in.NextRunAt
	}

	stepsJSON, err := json.Marshal(cur.Steps)
	if err != nil {
		return model.Workflow{}, err
	}
	enabled := 0
	if cur.Enabled {
		enabled = 1
	}
	var interval any
	if cur.ScheduleIntervalMinutes != nil {
		interval = *cur.ScheduleIntervalMinutes
	}
	var nextRun any
	if cur.NextRunAt != nil {
		nextRun = formatTime(*cur.NextRunAt)
	}
	_, err = s.db.ExecContext(ctx, `
		UPDATE workflows
		SET name = ?, description = ?, enabled = ?, steps_json = ?, schedule_kind = ?,
		    schedule_interval_minutes = ?, next_run_at = ?, updated_at = ?,
		    trigger_json = ?, conditions_json = ?
		WHERE id = ?
	`, cur.Name, cur.Description, enabled, string(stepsJSON), cur.ScheduleKind,
		interval, nextRun, formatTime(time.Now().UTC()),
		jsonColumn(cur.Trigger), jsonColumn(cur.Conditions), id)
	if err != nil {
		return model.Workflow{}, err
	}
	return s.GetWorkflow(ctx, id)
}

func (s *Store) DeleteWorkflow(ctx context.Context, id string) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM workflows WHERE id = ?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Store) ListDueScheduledWorkflows(ctx context.Context, now time.Time) ([]model.Workflow, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, name, description, enabled, steps_json, schedule_kind,
		       schedule_interval_minutes, next_run_at, last_run_at,
		       created_by_user_id, created_at, updated_at, trigger_json, conditions_json
		FROM workflows
		WHERE enabled = 1 AND schedule_kind = 'interval'
		  AND schedule_interval_minutes IS NOT NULL
		  AND next_run_at IS NOT NULL AND next_run_at <= ?
		ORDER BY next_run_at ASC
	`, formatTime(now))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.Workflow
	for rows.Next() {
		wf, err := scanWorkflow(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, wf)
	}
	return out, rows.Err()
}

func (s *Store) MarkWorkflowTriggered(ctx context.Context, id string, ranAt time.Time, nextRun *time.Time) error {
	var next any
	if nextRun != nil {
		next = formatTime(*nextRun)
	}
	_, err := s.db.ExecContext(ctx, `
		UPDATE workflows SET last_run_at = ?, next_run_at = COALESCE(?, next_run_at), updated_at = ?
		WHERE id = ?
	`, formatTime(ranAt), next, formatTime(ranAt), id)
	return err
}

func scanWorkflow(scanner interface{ Scan(dest ...any) error }) (model.Workflow, error) {
	var wf model.Workflow
	var enabled int
	var stepsJSON string
	var interval sql.NullInt64
	var nextRun, lastRun, createdBy sql.NullString
	var createdAt, updatedAt, trigger, conditions string
	err := scanner.Scan(
		&wf.ID, &wf.Name, &wf.Description, &enabled, &stepsJSON, &wf.ScheduleKind,
		&interval, &nextRun, &lastRun, &createdBy, &createdAt, &updatedAt, &trigger, &conditions,
	)
	if err != nil {
		return model.Workflow{}, err
	}
	wf.Enabled = enabled == 1
	wf.Trigger = parseColumn[model.Trigger](trigger)
	wf.Conditions = parseColumn[model.Conditions](conditions)
	_ = json.Unmarshal([]byte(stepsJSON), &wf.Steps)
	if wf.Steps == nil {
		wf.Steps = []model.WorkflowStep{}
	}
	if interval.Valid {
		v := int(interval.Int64)
		wf.ScheduleIntervalMinutes = &v
	}
	wf.NextRunAt = parseNullTime(nextRun)
	wf.LastRunAt = parseNullTime(lastRun)
	if createdBy.Valid {
		v := createdBy.String
		wf.CreatedByUserID = &v
	}
	wf.CreatedAt = parseTime(createdAt)
	wf.UpdatedAt = parseTime(updatedAt)
	return wf, nil
}

// ---------- Jobs & Job Logs ----------

func (s *Store) CreateJob(ctx context.Context, j model.Job) (model.Job, error) {
	if j.ID == "" {
		j.ID = auth.GenerateID("job")
	}
	if j.CreatedAt.IsZero() {
		j.CreatedAt = time.Now().UTC()
	}
	if j.TriggeredBy == "" {
		j.TriggeredBy = "manual"
	}
	if j.Steps == nil {
		j.Steps = []model.JobStepState{}
	}
	stepsJSON, _ := json.Marshal(j.Steps)
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO jobs (
			id, kind, workflow_id, workflow_name, device_id, title, triggered_by,
			requested_by_user_id, requested_by_email, status, current_step, total_steps,
			steps_state_json, error_message, created_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, j.ID, j.Kind, j.WorkflowID, j.WorkflowName, j.DeviceID, j.Title, j.TriggeredBy,
		j.RequestedByUserID, j.RequestedByEmail, j.Status, j.CurrentStep, j.TotalSteps,
		string(stepsJSON), j.ErrorMessage, formatTime(j.CreatedAt))
	if err != nil {
		return model.Job{}, err
	}
	return s.GetJob(ctx, j.ID)
}

func (s *Store) UpdateJob(ctx context.Context, j model.Job) (model.Job, error) {
	stepsJSON, _ := json.Marshal(j.Steps)
	var started, completed any
	if j.StartedAt != nil {
		started = formatTime(*j.StartedAt)
	}
	if j.CompletedAt != nil {
		completed = formatTime(*j.CompletedAt)
	}
	_, err := s.db.ExecContext(ctx, `
		UPDATE jobs
		SET status = ?, current_step = ?, total_steps = ?, steps_state_json = ?,
		    error_message = ?, started_at = ?, completed_at = ?
		WHERE id = ?
	`, j.Status, j.CurrentStep, j.TotalSteps, string(stepsJSON), j.ErrorMessage, started, completed, j.ID)
	if err != nil {
		return model.Job{}, err
	}
	return s.GetJob(ctx, j.ID)
}

func (s *Store) GetJob(ctx context.Context, id string) (model.Job, error) {
	row := s.db.QueryRowContext(ctx, `
		SELECT id, kind, workflow_id, workflow_name, device_id, title, triggered_by,
		       requested_by_user_id, requested_by_email, status, current_step, total_steps,
		       steps_state_json, error_message, created_at, started_at, completed_at
		FROM jobs WHERE id = ?
	`, id)
	j, err := scanJob(row)
	if errors.Is(err, sql.ErrNoRows) {
		return model.Job{}, ErrNotFound
	}
	return j, err
}

func (s *Store) ListJobs(ctx context.Context, workflowID string, limit int) ([]model.Job, error) {
	if limit <= 0 || limit > 100 {
		limit = 50
	}
	var rows *sql.Rows
	var err error
	if workflowID != "" {
		rows, err = s.db.QueryContext(ctx, `
			SELECT id, kind, workflow_id, workflow_name, device_id, title, triggered_by,
			       requested_by_user_id, requested_by_email, status, current_step, total_steps,
			       steps_state_json, error_message, created_at, started_at, completed_at
			FROM jobs WHERE workflow_id = ? ORDER BY created_at DESC LIMIT ?
		`, workflowID, limit)
	} else {
		rows, err = s.db.QueryContext(ctx, `
			SELECT id, kind, workflow_id, workflow_name, device_id, title, triggered_by,
			       requested_by_user_id, requested_by_email, status, current_step, total_steps,
			       steps_state_json, error_message, created_at, started_at, completed_at
			FROM jobs ORDER BY created_at DESC LIMIT ?
		`, limit)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.Job{}
	for rows.Next() {
		j, err := scanJob(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, j)
	}
	return out, rows.Err()
}

func (s *Store) AppendJobLog(ctx context.Context, jobID string, stepIndex int, level, message string) (model.JobLog, error) {
	now := time.Now().UTC()
	if level == "" {
		level = "info"
	}
	res, err := s.db.ExecContext(ctx, `
		INSERT INTO job_logs (job_id, step_index, level, message, created_at)
		VALUES (?, ?, ?, ?, ?)
	`, jobID, stepIndex, level, message, formatTime(now))
	if err != nil {
		return model.JobLog{}, err
	}
	id, _ := res.LastInsertId()
	return model.JobLog{
		ID:        id,
		JobID:     jobID,
		StepIndex: stepIndex,
		Level:     level,
		Message:   message,
		CreatedAt: now,
	}, nil
}

func (s *Store) ListJobLogs(ctx context.Context, jobID string, limit int) ([]model.JobLog, error) {
	if limit <= 0 || limit > 500 {
		limit = 200
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, job_id, step_index, level, message, created_at
		FROM job_logs WHERE job_id = ? ORDER BY id ASC LIMIT ?
	`, jobID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.JobLog{}
	for rows.Next() {
		var l model.JobLog
		var createdAt string
		if err := rows.Scan(&l.ID, &l.JobID, &l.StepIndex, &l.Level, &l.Message, &createdAt); err != nil {
			return nil, err
		}
		l.CreatedAt = parseTime(createdAt)
		out = append(out, l)
	}
	return out, rows.Err()
}

func (s *Store) FailInterruptedJobsOnBoot(ctx context.Context) error {
	now := formatTime(time.Now().UTC())
	_, err := s.db.ExecContext(ctx, `
		UPDATE jobs
		SET status = 'failed', error_message = 'Control plane restarted before completion', completed_at = ?
		WHERE status IN ('queued', 'running')
	`, now)
	return err
}

func scanJob(scanner interface{ Scan(dest ...any) error }) (model.Job, error) {
	var j model.Job
	var wfID, devID, reqUID, startedAt, completedAt sql.NullString
	var stepsJSON, createdAt string
	err := scanner.Scan(
		&j.ID, &j.Kind, &wfID, &j.WorkflowName, &devID, &j.Title, &j.TriggeredBy,
		&reqUID, &j.RequestedByEmail, &j.Status, &j.CurrentStep, &j.TotalSteps,
		&stepsJSON, &j.ErrorMessage, &createdAt, &startedAt, &completedAt,
	)
	if err != nil {
		return model.Job{}, err
	}
	if wfID.Valid {
		v := wfID.String
		j.WorkflowID = &v
	}
	if devID.Valid {
		v := devID.String
		j.DeviceID = &v
	}
	if reqUID.Valid {
		v := reqUID.String
		j.RequestedByUserID = &v
	}
	_ = json.Unmarshal([]byte(stepsJSON), &j.Steps)
	if j.Steps == nil {
		j.Steps = []model.JobStepState{}
	}
	j.CreatedAt = parseTime(createdAt)
	j.StartedAt = parseNullTime(startedAt)
	j.CompletedAt = parseNullTime(completedAt)
	return j, nil
}

// ListTriggeredWorkflows returns enabled workflows that start on their own.
func (s *Store) ListTriggeredWorkflows(ctx context.Context) ([]model.Workflow, error) {
	all, err := s.ListWorkflows(ctx)
	if err != nil {
		return nil, err
	}
	out := all[:0]
	for _, wf := range all {
		if wf.Enabled && wf.Trigger != nil {
			out = append(out, wf)
		}
	}
	return out, nil
}

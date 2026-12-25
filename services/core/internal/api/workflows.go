package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/vctr/compute-hub/services/core/internal/audit"
	"github.com/vctr/compute-hub/services/core/internal/model"
	"github.com/vctr/compute-hub/services/core/internal/store"
	"github.com/vctr/compute-hub/services/core/internal/workflows"
)

func (s *Server) handleListWorkflows(w http.ResponseWriter, r *http.Request) {
	items, err := s.store.ListWorkflows(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to list workflows")
		return
	}
	for i := range items {
		workflows.EnrichWorkflow(&items[i])
	}
	devs, _ := s.store.ListDevices(r.Context())
	writeJSON(w, http.StatusOK, map[string]any{
		"workflows":   items,
		"templates":   workflows.Templates(devs),
		"webhook_set": s.cfg.NotifyWebhookURL != "",
		// Daily triggers and time windows use the server's clock.
		"server_timezone": time.Now().Format("MST"),
	})
}

func (s *Server) handleCreateWorkflow(w http.ResponseWriter, r *http.Request) {
	u := userFromCtx(r)
	var req struct {
		Name                    string               `json:"name"`
		Description             string               `json:"description"`
		Enabled                 *bool                `json:"enabled"`
		Steps                   []model.WorkflowStep `json:"steps"`
		ScheduleKind            string               `json:"schedule_kind"`
		ScheduleIntervalMinutes *int                 `json:"schedule_interval_minutes"`
		Trigger                 *model.Trigger       `json:"trigger"`
		Conditions              *model.Conditions    `json:"conditions"`
		Confirm                 bool                 `json:"confirm"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_body", "Invalid JSON payload")
		return
	}
	name := strings.TrimSpace(req.Name)
	if name == "" || len(name) > 120 {
		writeError(w, http.StatusBadRequest, "invalid_name", "Workflow name must be 1–120 characters")
		return
	}
	if err := workflows.ValidateSteps(req.Steps); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_steps", err.Error())
		return
	}
	// Verify referenced devices exist and are not demo records.
	for _, stp := range withAutomationDevices(req.Steps, req.Trigger, req.Conditions) {
		if stp.DeviceID != "" {
			dev, err := s.store.GetDevice(r.Context(), stp.DeviceID)
			if errors.Is(err, store.ErrNotFound) {
				writeError(w, http.StatusBadRequest, "device_not_found", "Referenced device not found: "+stp.DeviceID)
				return
			}
			if dev.IsDemo {
				writeError(w, http.StatusUnprocessableEntity, "demo_device", "Workflows cannot target demo devices ("+dev.Name+"). Enroll a real device first.")
				return
			}
		}
	}

	reqConfirm, minRole := workflows.AssessRisk(req.Steps)
	if !u.Role.Allows(minRole) {
		writeError(w, http.StatusForbidden, "forbidden", "Creating a workflow with "+string(minRole)+"-only steps requires the "+string(minRole)+" role")
		return
	}
	if !s.allowedSteps(w, r, req.Steps) {
		return
	}
	schedKind := req.ScheduleKind
	if schedKind == "" {
		schedKind = "manual"
	}
	if code, err := checkAutomation(schedKind, req.ScheduleIntervalMinutes, req.Steps, req.Trigger, req.Conditions, reqConfirm, req.Confirm); err != nil {
		writeError(w, http.StatusBadRequest, code, err.Error())
		return
	}

	enabled := true
	if req.Enabled != nil {
		enabled = *req.Enabled
	}
	var nextRun *time.Time
	if enabled && schedKind == "interval" && req.ScheduleIntervalMinutes != nil {
		t := time.Now().UTC().Add(time.Duration(*req.ScheduleIntervalMinutes) * time.Minute)
		nextRun = &t
	}

	wf, err := s.store.CreateWorkflow(r.Context(), store.CreateWorkflowInput{
		Name:                    name,
		Description:             req.Description,
		Enabled:                 enabled,
		Steps:                   req.Steps,
		ScheduleKind:            schedKind,
		ScheduleIntervalMinutes: req.ScheduleIntervalMinutes,
		NextRunAt:               nextRun,
		CreatedByUserID:         &u.ID,
		Trigger:                 req.Trigger,
		Conditions:              req.Conditions,
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to create workflow")
		return
	}
	workflows.EnrichWorkflow(&wf)
	s.hub.Broadcast("workflow.updated", wf)
	s.audit.Record(r.Context(), audit.Entry{
		ActorUserID:  &u.ID,
		ActorEmail:   u.Email,
		ActorType:    "user",
		Action:       "workflow.created",
		ResourceType: "workflow",
		ResourceID:   wf.ID,
		Outcome:      "success",
		IPAddress:    audit.ClientIP(r),
		UserAgent:    r.UserAgent(),
		Details:      map[string]any{"name": wf.Name, "steps": len(wf.Steps), "schedule": wf.ScheduleKind},
	})
	writeJSON(w, http.StatusCreated, map[string]any{"workflow": wf})
}

func (s *Server) handleUpdateWorkflow(w http.ResponseWriter, r *http.Request) {
	u := userFromCtx(r)
	id := r.PathValue("id")
	cur, err := s.store.GetWorkflow(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "not_found", "Workflow not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to load workflow")
		return
	}

	var req struct {
		Name                    *string               `json:"name"`
		Description             *string               `json:"description"`
		Enabled                 *bool                 `json:"enabled"`
		Steps                   *[]model.WorkflowStep `json:"steps"`
		ScheduleKind            *string               `json:"schedule_kind"`
		ScheduleIntervalMinutes *int                  `json:"schedule_interval_minutes"`
		// Absent keeps the value, null removes it.
		Trigger    json.RawMessage `json:"trigger"`
		Conditions json.RawMessage `json:"conditions"`
		Confirm    bool            `json:"confirm"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_body", "Invalid JSON payload")
		return
	}

	nextTrigger, nextConditions := cur.Trigger, cur.Conditions
	if req.Trigger != nil {
		nextTrigger = nil
		if err := json.Unmarshal(req.Trigger, &nextTrigger); err != nil {
			writeError(w, http.StatusBadRequest, "invalid_trigger", "Invalid trigger")
			return
		}
	}
	if req.Conditions != nil {
		nextConditions = nil
		if err := json.Unmarshal(req.Conditions, &nextConditions); err != nil {
			writeError(w, http.StatusBadRequest, "invalid_trigger", "Invalid conditions")
			return
		}
	}
	for _, stp := range withAutomationDevices(nil, nextTrigger, nextConditions) {
		if req.Trigger == nil && req.Conditions == nil {
			break
		}
		if dev, err := s.store.GetDevice(r.Context(), stp.DeviceID); err != nil || dev.IsDemo {
			writeError(w, http.StatusBadRequest, "device_not_found", "Trigger device not found or a demo device")
			return
		}
	}

	nextSteps := cur.Steps
	if req.Steps != nil {
		if err := workflows.ValidateSteps(*req.Steps); err != nil {
			writeError(w, http.StatusBadRequest, "invalid_steps", err.Error())
			return
		}
		for _, stp := range *req.Steps {
			if stp.DeviceID != "" {
				dev, err := s.store.GetDevice(r.Context(), stp.DeviceID)
				if errors.Is(err, store.ErrNotFound) {
					writeError(w, http.StatusBadRequest, "device_not_found", "Referenced device not found: "+stp.DeviceID)
					return
				}
				if dev.IsDemo {
					writeError(w, http.StatusUnprocessableEntity, "demo_device", "Workflows cannot target demo devices.")
					return
				}
			}
		}
		nextSteps = *req.Steps
	}

	reqConfirm, minRole := workflows.AssessRisk(nextSteps)
	if !u.Role.Allows(minRole) {
		writeError(w, http.StatusForbidden, "forbidden", "Editing this workflow requires the "+string(minRole)+" role")
		return
	}
	if !s.allowedSteps(w, r, nextSteps) {
		return
	}
	nextKind := cur.ScheduleKind
	if req.ScheduleKind != nil {
		nextKind = *req.ScheduleKind
	}
	nextInterval := cur.ScheduleIntervalMinutes
	if req.ScheduleIntervalMinutes != nil {
		nextInterval = req.ScheduleIntervalMinutes
	}
	// Pausing and renaming an armed automation needs no new confirmation.
	confirmed := req.Confirm || (req.Steps == nil && req.Trigger == nil && req.ScheduleKind == nil && req.ScheduleIntervalMinutes == nil)
	if code, err := checkAutomation(nextKind, nextInterval, nextSteps, nextTrigger, nextConditions, reqConfirm, confirmed); err != nil {
		writeError(w, http.StatusBadRequest, code, err.Error())
		return
	}
	nextEnabled := cur.Enabled
	if req.Enabled != nil {
		nextEnabled = *req.Enabled
	}

	upd := store.UpdateWorkflowInput{
		Name:                    req.Name,
		Description:             req.Description,
		Enabled:                 req.Enabled,
		Steps:                   req.Steps,
		ScheduleKind:            req.ScheduleKind,
		ScheduleIntervalMinutes: req.ScheduleIntervalMinutes,
		SetAutomation:           true,
		Trigger:                 nextTrigger,
		Conditions:              nextConditions,
	}
	if nextEnabled && nextKind == "interval" && nextInterval != nil {
		t := time.Now().UTC().Add(time.Duration(*nextInterval) * time.Minute)
		upd.NextRunAt = &t
	} else {
		upd.ClearNextRun = true
	}

	wf, err := s.store.UpdateWorkflow(r.Context(), id, upd)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to update workflow")
		return
	}
	workflows.EnrichWorkflow(&wf)
	s.hub.Broadcast("workflow.updated", wf)
	s.audit.Record(r.Context(), audit.Entry{
		ActorUserID:  &u.ID,
		ActorEmail:   u.Email,
		ActorType:    "user",
		Action:       "workflow.updated",
		ResourceType: "workflow",
		ResourceID:   wf.ID,
		Outcome:      "success",
		IPAddress:    audit.ClientIP(r),
		UserAgent:    r.UserAgent(),
	})
	writeJSON(w, http.StatusOK, map[string]any{"workflow": wf})
}

func (s *Server) handleDeleteWorkflow(w http.ResponseWriter, r *http.Request) {
	u := userFromCtx(r)
	id := r.PathValue("id")
	var req struct {
		Confirm bool `json:"confirm"`
	}
	if r.ContentLength > 0 {
		if err := decodeJSON(r, &req); err != nil {
			writeError(w, http.StatusBadRequest, "invalid_body", "Invalid JSON payload")
			return
		}
	} else if r.URL.Query().Get("confirm") == "true" {
		req.Confirm = true
	}
	if !req.Confirm {
		writeError(w, http.StatusBadRequest, "confirmation_required", "Deleting a workflow requires confirm=true")
		return
	}
	if err := s.store.DeleteWorkflow(r.Context(), id); errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "not_found", "Workflow not found")
		return
	} else if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to delete workflow")
		return
	}
	s.hub.Broadcast("workflow.deleted", map[string]string{"id": id})
	s.audit.Record(r.Context(), audit.Entry{
		ActorUserID:  &u.ID,
		ActorEmail:   u.Email,
		ActorType:    "user",
		Action:       "workflow.deleted",
		ResourceType: "workflow",
		ResourceID:   id,
		Outcome:      "success",
		IPAddress:    audit.ClientIP(r),
		UserAgent:    r.UserAgent(),
	})
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleRunWorkflow(w http.ResponseWriter, r *http.Request) {
	u := userFromCtx(r)
	id := r.PathValue("id")
	wf, err := s.store.GetWorkflow(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "not_found", "Workflow not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to load workflow")
		return
	}
	workflows.EnrichWorkflow(&wf)

	var req struct {
		Confirm bool `json:"confirm"`
	}
	if r.ContentLength > 0 {
		if err := decodeJSON(r, &req); err != nil {
			writeError(w, http.StatusBadRequest, "invalid_body", "Invalid JSON payload")
			return
		}
	}
	if !u.Role.Allows(wf.MinRole) {
		s.audit.Record(r.Context(), audit.Entry{
			ActorUserID:  &u.ID,
			ActorEmail:   u.Email,
			ActorType:    "user",
			Action:       "workflow.run",
			ResourceType: "workflow",
			ResourceID:   wf.ID,
			Outcome:      "denied",
			IPAddress:    audit.ClientIP(r),
			Details:      map[string]any{"required_role": string(wf.MinRole)},
		})
		writeError(w, http.StatusForbidden, "forbidden", "Running this workflow requires the "+string(wf.MinRole)+" role")
		return
	}
	if !s.allowedSteps(w, r, wf.Steps) {
		return
	}
	if wf.RequiresConfirm && !req.Confirm {
		writeError(w, http.StatusBadRequest, "confirmation_required", "This workflow contains destructive steps and requires confirm=true")
		return
	}

	job, err := s.workflows.EnqueueWorkflow(r.Context(), wf, "manual", &u.ID, u.Email)
	if err != nil {
		writeError(w, http.StatusBadRequest, "enqueue_failed", err.Error())
		return
	}
	_ = s.store.MarkWorkflowTriggered(r.Context(), wf.ID, time.Now().UTC(), nil)

	s.audit.Record(r.Context(), audit.Entry{
		ActorUserID:  &u.ID,
		ActorEmail:   u.Email,
		ActorType:    actorTypeFromCtx(r),
		Action:       "workflow.run",
		ResourceType: "job",
		ResourceID:   job.ID,
		Outcome:      "success",
		IPAddress:    audit.ClientIP(r),
		UserAgent:    r.UserAgent(),
		Details:      map[string]any{"workflow_id": wf.ID, "workflow_name": wf.Name},
	})
	writeJSON(w, http.StatusAccepted, map[string]any{"job": job})
}

// ---------- Persistent Jobs ----------

func (s *Server) handleListJobs(w http.ResponseWriter, r *http.Request) {
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	items, err := s.store.ListJobs(r.Context(), r.URL.Query().Get("workflow_id"), limit)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to list jobs")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"jobs": items})
}

func (s *Server) handleGetJob(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	job, err := s.store.GetJob(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "not_found", "Job not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to load job")
		return
	}
	logs, _ := s.store.ListJobLogs(r.Context(), id, 300)
	writeJSON(w, http.StatusOK, map[string]any{"job": job, "logs": logs})
}

func (s *Server) handleCancelJob(w http.ResponseWriter, r *http.Request) {
	u := userFromCtx(r)
	id := r.PathValue("id")
	cur, err := s.store.GetJob(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "not_found", "Job not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to load job")
		return
	}
	if u.Role != model.RoleAdmin && (cur.RequestedByUserID == nil || *cur.RequestedByUserID != u.ID) {
		writeError(w, http.StatusForbidden, "forbidden", "Only admins can cancel another user's job")
		return
	}
	cancelled, err := s.workflows.Cancel(r.Context(), id, u.Email)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to cancel job")
		return
	}
	s.audit.Record(r.Context(), audit.Entry{
		ActorUserID:  &u.ID,
		ActorEmail:   u.Email,
		ActorType:    "user",
		Action:       "job.cancelled",
		ResourceType: "job",
		ResourceID:   id,
		Outcome:      "success",
		IPAddress:    audit.ClientIP(r),
		UserAgent:    r.UserAgent(),
	})
	writeJSON(w, http.StatusOK, map[string]any{"job": cancelled})
}

// withAutomationDevices adds the devices a trigger refers to, so the same
// existence and demo checks cover them.
func withAutomationDevices(steps []model.WorkflowStep, tr *model.Trigger, c *model.Conditions) []model.WorkflowStep {
	out := append([]model.WorkflowStep{}, steps...)
	if tr != nil && tr.DeviceID != "" {
		out = append(out, model.WorkflowStep{DeviceID: tr.DeviceID})
	}
	if c != nil && c.DeviceOnline != "" {
		out = append(out, model.WorkflowStep{DeviceID: c.DeviceOnline})
	}
	return out
}

func checkAutomation(kind string, interval *int, steps []model.WorkflowStep, tr *model.Trigger, c *model.Conditions, needsConfirm, confirmed bool) (string, error) {
	unattended := workflows.UnattendedAllowed(steps)
	if err := workflows.ValidateSchedule(kind, interval, !unattended); err != nil {
		return "invalid_schedule", err
	}
	if err := workflows.ValidateTrigger(tr, c); err != nil {
		return "invalid_trigger", err
	}
	automatic := tr != nil || kind == "interval"
	if tr != nil && kind == "interval" {
		return "invalid_trigger", errors.New("choose either an interval or a trigger")
	}
	if tr != nil && !unattended {
		return "invalid_trigger", errors.New("automations cannot contain steps that need confirmation on each run")
	}
	if automatic && needsConfirm && !confirmed {
		return "confirmation_required", errors.New("this puts a device to sleep on its own: send confirm: true")
	}
	return "", nil
}

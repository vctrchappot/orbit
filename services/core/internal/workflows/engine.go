package workflows

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/vctr/compute-hub/services/core/internal/actions"
	"github.com/vctr/compute-hub/services/core/internal/audit"
	"github.com/vctr/compute-hub/services/core/internal/config"
	"github.com/vctr/compute-hub/services/core/internal/hub"
	"github.com/vctr/compute-hub/services/core/internal/model"
	"github.com/vctr/compute-hub/services/core/internal/store"
	"github.com/vctr/compute-hub/services/core/internal/wake"
	"github.com/vctr/compute-hub/services/core/internal/wol"
)

const MaxSteps = 12

// ValidateSteps enforces the strict declarative workflow allowlist (no arbitrary shell execution).
func ValidateSteps(steps []model.WorkflowStep) error {
	if len(steps) == 0 {
		return errors.New("workflow must contain at least 1 step")
	}
	if len(steps) > MaxSteps {
		return fmt.Errorf("workflow may contain at most %d steps", MaxSteps)
	}
	for i, s := range steps {
		switch s.Type {
		case "wake_device":
			if strings.TrimSpace(s.DeviceID) == "" {
				return fmt.Errorf("step %d (wake_device): device_id is required", i+1)
			}
		case "wait_for_online":
			if strings.TrimSpace(s.DeviceID) == "" {
				return fmt.Errorf("step %d (wait_for_online): device_id is required", i+1)
			}
			if s.TimeoutSeconds != 0 && (s.TimeoutSeconds < 5 || s.TimeoutSeconds > 600) {
				return fmt.Errorf("step %d (wait_for_online): timeout_seconds must be between 5 and 600", i+1)
			}
		case "device_action":
			if strings.TrimSpace(s.DeviceID) == "" {
				return fmt.Errorf("step %d (device_action): device_id is required", i+1)
			}
			def, ok := actions.Lookup(s.ActionType)
			if !ok || def.ServiceAction || def.ID == "update_agent" {
				return fmt.Errorf("step %d (device_action): %q is not an allowlisted device action", i+1, s.ActionType)
			}
		case "service_action":
			if strings.TrimSpace(s.DeviceID) == "" {
				return fmt.Errorf("step %d (service_action): device_id is required", i+1)
			}
			def, ok := actions.Lookup(s.ActionType)
			if !ok || !def.ServiceAction {
				return fmt.Errorf("step %d (service_action): %q is not an allowlisted service action", i+1, s.ActionType)
			}
			if err := actions.ValidateServiceParams(def.ID, actions.ServiceParams{
				Service: s.Service,
				Target:  s.Target,
			}); err != nil {
				return fmt.Errorf("step %d (service_action): %w", i+1, err)
			}
		case "wait_for_service":
			if strings.TrimSpace(s.DeviceID) == "" {
				return fmt.Errorf("step %d (wait_for_service): device_id is required", i+1)
			}
			if err := actions.ValidateServiceParams("service_start", actions.ServiceParams{Service: s.Service, Target: s.Target}); err != nil {
				return fmt.Errorf("step %d (wait_for_service): %w", i+1, err)
			}
			if s.TimeoutSeconds != 0 && (s.TimeoutSeconds < 5 || s.TimeoutSeconds > 900) {
				return fmt.Errorf("step %d (wait_for_service): timeout_seconds must be between 5 and 900", i+1)
			}
		case "sleep_when_idle":
			if strings.TrimSpace(s.DeviceID) == "" {
				return fmt.Errorf("step %d (sleep_when_idle): device_id is required", i+1)
			}
			if s.IdleMinutes < 1 || s.IdleMinutes > 240 {
				return fmt.Errorf("step %d (sleep_when_idle): idle_minutes must be between 1 and 240", i+1)
			}
			if i != len(steps)-1 {
				return fmt.Errorf("step %d (sleep_when_idle): must be the last step", i+1)
			}
		case "delay":
			if s.DelaySeconds < 1 || s.DelaySeconds > 300 {
				return fmt.Errorf("step %d (delay): delay_seconds must be between 1 and 300", i+1)
			}
		case "notify":
			msg := strings.TrimSpace(s.Message)
			if msg == "" || len(msg) > 500 {
				return fmt.Errorf("step %d (notify): message must be 1–500 characters", i+1)
			}
		default:
			return fmt.Errorf("step %d: unsupported step type %q", i+1, s.Type)
		}
	}
	return nil
}

// AssessRisk computes whether running this workflow requires explicit confirmation and its minimum role.
func AssessRisk(steps []model.WorkflowStep) (requiresConfirm bool, minRole model.Role) {
	minRole = model.RoleOperator
	for _, s := range steps {
		actionType := s.ActionType
		if s.Type == "sleep_when_idle" {
			actionType = "sleep"
		}
		if s.Type == "device_action" || s.Type == "service_action" || s.Type == "sleep_when_idle" {
			if def, ok := actions.Lookup(actionType); ok {
				if def.RequiresConfirm {
					requiresConfirm = true
				}
				if def.MinRole.Level() > minRole.Level() {
					minRole = def.MinRole
				}
			}
		}
	}
	return requiresConfirm, minRole
}

func EnrichWorkflow(wf *model.Workflow) {
	wf.RequiresConfirm, wf.MinRole = AssessRisk(wf.Steps)
}

func ValidateSchedule(kind string, intervalMin *int, needsPerson bool) error {
	switch kind {
	case "", "manual":
		return nil
	case "interval":
		if needsPerson {
			return errors.New("scheduled workflows cannot contain destructive or confirmation-gated steps")
		}
		if intervalMin == nil || *intervalMin < 5 || *intervalMin > 10080 {
			return errors.New("schedule_interval_minutes must be between 5 and 10080 (7 days)")
		}
		return nil
	default:
		return fmt.Errorf("invalid schedule_kind %q (must be manual or interval)", kind)
	}
}

func stepLabel(s model.WorkflowStep) string {
	if strings.TrimSpace(s.Label) != "" {
		return strings.TrimSpace(s.Label)
	}
	switch s.Type {
	case "wake_device":
		return "Send Wake-on-LAN"
	case "wait_for_online":
		return "Wait for agent online"
	case "device_action":
		if def, ok := actions.Lookup(s.ActionType); ok {
			return def.Label
		}
		return s.ActionType
	case "service_action":
		if s.Target != "" {
			return fmt.Sprintf("%s (%s: %s)", s.ActionType, s.Service, s.Target)
		}
		return fmt.Sprintf("%s (%s)", s.ActionType, s.Service)
	case "delay":
		return fmt.Sprintf("Wait %ds", s.DelaySeconds)
	case "notify":
		return "Send notification"
	default:
		return s.Type
	}
}

// Template describes a ready-to-customize workflow preset tailored to the user's fleet.
type Template struct {
	ID          string               `json:"id"`
	Name        string               `json:"name"`
	Description string               `json:"description"`
	Badge       string               `json:"badge"`
	Steps       []model.WorkflowStep `json:"steps"`
}

// Templates returns Mac-first workflow presets pre-populated with real device IDs when available.
func Templates(devices []model.Device) []Template {
	var macID, desktopID string
	for _, d := range devices {
		if d.IsDemo {
			continue
		}
		if macID == "" && strings.EqualFold(d.OS, "darwin") {
			macID = d.ID
		}
		if desktopID == "" && (d.Kind == "desktop" || strings.EqualFold(d.OS, "windows")) {
			desktopID = d.ID
		}
	}
	if macID == "" {
		for _, d := range devices {
			if strings.EqualFold(d.OS, "darwin") {
				macID = d.ID
				break
			}
		}
	}
	if desktopID == "" {
		for _, d := range devices {
			if d.Kind == "desktop" {
				desktopID = d.ID
				break
			}
		}
	}

	return []Template{
		{
			ID:          "mac_health_refresh",
			Name:        "MacBook Health & Telemetry Refresh",
			Description: "Ping the MacBook Pro agent, pull fresh CPU/GPU/Ollama metrics, and confirm readiness.",
			Badge:       "Mac · Safe",
			Steps: []model.WorkflowStep{
				{Type: "device_action", Label: "Ping MacBook agent", DeviceID: macID, ActionType: "ping_agent"},
				{Type: "device_action", Label: "Refresh telemetry & services", DeviceID: macID, ActionType: "refresh_metrics"},
				{Type: "notify", Label: "Notify ready", Message: "MacBook Pro telemetry and services refreshed."},
			},
		},
		{
			ID:          "mac_start_ollama",
			Name:        "Start Ollama on MacBook Pro",
			Description: "Verify MacBook connectivity, start the local Ollama service, and notify when ready for local LLM work.",
			Badge:       "Mac · AI",
			Steps: []model.WorkflowStep{
				{Type: "wait_for_online", Label: "Confirm MacBook online", DeviceID: macID, TimeoutSeconds: 30},
				{Type: "service_action", Label: "Start Ollama", DeviceID: macID, ActionType: "service_start", Service: "ollama"},
				{Type: "notify", Label: "Notify Ollama ready", Message: "Ollama is running on MacBook Pro M4 Pro."},
			},
		},
		{
			ID:          "mac_lock_away",
			Name:        "Lock MacBook Screen",
			Description: "Immediately sleep/lock the MacBook Pro display and send a confirmation notification.",
			Badge:       "Mac · Quick",
			Steps: []model.WorkflowStep{
				{Type: "device_action", Label: "Lock MacBook screen", DeviceID: macID, ActionType: "lock_screen"},
				{Type: "notify", Label: "Confirm locked", Message: "MacBook Pro display locked via Orbit."},
			},
		},
		{
			ID:          "wake_gpu_desktop_ollama",
			Name:        "Wake GPU Desktop & Start Ollama",
			Description: "Send Wake-on-LAN to a Windows desktop, wait for its agent to reconnect over Tailscale, start Ollama, and notify.",
			Badge:       "Desktop · WoL",
			Steps: []model.WorkflowStep{
				{Type: "wake_device", Label: "Send Wake-on-LAN", DeviceID: desktopID},
				{Type: "wait_for_online", Label: "Await agent reconnect", DeviceID: desktopID, TimeoutSeconds: 180},
				{Type: "service_action", Label: "Start Ollama", DeviceID: desktopID, ActionType: "service_start", Service: "ollama"},
				{Type: "notify", Label: "Notify ready", Message: "GPU Desktop is online with Ollama running."},
			},
		},
	}
}

// Runner executes persistent workflow jobs with live log streaming, cancellation, and scheduling.
type Runner struct {
	cfg    config.Config
	store  *store.Store
	hub    *hub.Hub
	audit  *audit.Recorder
	wol    wol.Sender
	logger *slog.Logger

	mu      sync.Mutex
	active  map[string]context.CancelFunc
	jobs    map[string]string // running job -> workflow
	offline map[string]*time.Timer
	running map[string]bool // last seen state of watched services
	started time.Time

	// RemoteUse counts open terminals, screen views and tunnel connections.
	RemoteUse func(deviceID string) int
	// Timings, shortened by tests.
	IdleUnit     time.Duration
	SampleEvery  time.Duration
	Settle       time.Duration
	OfflineAfter time.Duration
	servicePoll  time.Duration
}

func (r *Runner) isRunning(workflowID string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, id := range r.jobs {
		if id == workflowID {
			return true
		}
	}
	return false
}

func NewRunner(cfg config.Config, st *store.Store, h *hub.Hub, aud *audit.Recorder, wolSender wol.Sender, logger *slog.Logger) *Runner {
	return &Runner{
		cfg:    cfg,
		store:  st,
		hub:    h,
		audit:  aud,
		wol:    wolSender,
		logger: logger,
		active: make(map[string]context.CancelFunc),

		jobs:         map[string]string{},
		offline:      map[string]*time.Timer{},
		running:      map[string]bool{},
		started:      time.Now(),
		IdleUnit:     time.Minute,
		SampleEvery:  30 * time.Second,
		Settle:       settle,
		OfflineAfter: offlineAfter,
		servicePoll:  2 * time.Second,
	}
}

func (r *Runner) EnqueueWorkflow(ctx context.Context, wf model.Workflow, triggeredBy string, userID *string, userEmail string) (model.Job, error) {
	if err := ValidateSteps(wf.Steps); err != nil {
		return model.Job{}, err
	}
	stepStates := make([]model.JobStepState, len(wf.Steps))
	var firstDevice *string
	for i, s := range wf.Steps {
		if firstDevice == nil && s.DeviceID != "" {
			id := s.DeviceID
			firstDevice = &id
		}
		stepStates[i] = model.JobStepState{
			Index:    i,
			Type:     s.Type,
			Label:    stepLabel(s),
			DeviceID: s.DeviceID,
			Status:   "pending",
		}
	}

	// Jobs Orbit creates itself belong to no stored workflow.
	var wfID *string
	if wf.ID != "" {
		id := wf.ID
		wfID = &id
	}
	job, err := r.store.CreateJob(ctx, model.Job{
		Kind:              "workflow",
		WorkflowID:        wfID,
		WorkflowName:      wf.Name,
		DeviceID:          firstDevice,
		Title:             wf.Name,
		TriggeredBy:       triggeredBy,
		RequestedByUserID: userID,
		RequestedByEmail:  userEmail,
		Status:            "queued",
		CurrentStep:       0,
		TotalSteps:        len(wf.Steps),
		Steps:             stepStates,
	})
	if err != nil {
		return model.Job{}, err
	}
	r.hub.Broadcast("job.updated", job)
	r.log(ctx, job.ID, -1, "info", fmt.Sprintf("Queued workflow %q (%d steps, trigger=%s)", wf.Name, len(wf.Steps), triggeredBy))

	runCtx, cancel := context.WithCancel(context.Background())
	r.mu.Lock()
	r.active[job.ID] = cancel
	r.jobs[job.ID] = wf.ID
	r.mu.Unlock()

	go r.execute(runCtx, job, wf.Steps, userID, userEmail)
	return job, nil
}

func (r *Runner) Cancel(ctx context.Context, jobID, actorEmail string) (model.Job, error) {
	r.mu.Lock()
	cancel, running := r.active[jobID]
	r.mu.Unlock()
	if running {
		cancel()
	}

	job, err := r.store.GetJob(ctx, jobID)
	if err != nil {
		return model.Job{}, err
	}
	if job.Status == "succeeded" || job.Status == "failed" || job.Status == "cancelled" {
		return job, nil
	}
	now := time.Now().UTC()
	job.Status = "cancelled"
	job.ErrorMessage = "Cancelled by " + actorEmail
	job.CompletedAt = &now
	for i := range job.Steps {
		if job.Steps[i].Status == "pending" || job.Steps[i].Status == "running" {
			job.Steps[i].Status = "skipped"
			job.Steps[i].Message = "Cancelled"
			job.Steps[i].CompletedAt = &now
		}
	}
	updated, err := r.store.UpdateJob(ctx, job)
	if err != nil {
		return model.Job{}, err
	}
	r.log(ctx, job.ID, -1, "warn", "Job cancelled by "+actorEmail)
	r.hub.Broadcast("job.updated", updated)
	return updated, nil
}

func (r *Runner) RunScheduler(ctx context.Context) {
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			r.tickSchedules(ctx)
			r.tickDaily(ctx)
		}
	}
}

func (r *Runner) tickSchedules(ctx context.Context) {
	now := time.Now().UTC()
	due, err := r.store.ListDueScheduledWorkflows(ctx, now)
	if err != nil {
		r.logger.Warn("workflow scheduler query failed", "error", err)
		return
	}
	for _, wf := range due {
		var next time.Time
		if wf.ScheduleIntervalMinutes != nil && *wf.ScheduleIntervalMinutes > 0 {
			next = now.Add(time.Duration(*wf.ScheduleIntervalMinutes) * time.Minute)
		}
		if !UnattendedAllowed(wf.Steps) {
			r.logger.Warn("skipping scheduled destructive workflow", "workflow_id", wf.ID)
			_ = r.store.MarkWorkflowTriggered(ctx, wf.ID, now, &next)
			continue
		}
		_ = r.store.MarkWorkflowTriggered(ctx, wf.ID, now, &next)
		if r.isRunning(wf.ID) {
			continue
		}
		job, err := r.EnqueueWorkflow(ctx, wf, "schedule", nil, "scheduler")
		if err != nil {
			r.logger.Warn("scheduled workflow enqueue failed", "workflow_id", wf.ID, "error", err)
			continue
		}
		r.audit.Record(ctx, audit.Entry{
			ActorType:    "system",
			ActorEmail:   "scheduler",
			Action:       "workflow.scheduled_run",
			ResourceType: "job",
			ResourceID:   job.ID,
			Outcome:      "success",
			Details:      map[string]any{"workflow_id": wf.ID, "workflow_name": wf.Name},
		})
	}
}

func (r *Runner) execute(ctx context.Context, job model.Job, steps []model.WorkflowStep, userID *string, userEmail string) {
	defer func() {
		r.mu.Lock()
		delete(r.active, job.ID)
		delete(r.jobs, job.ID)
		r.mu.Unlock()
	}()

	now := time.Now().UTC()
	job.Status = "running"
	job.StartedAt = &now
	job, _ = r.store.UpdateJob(ctx, job)
	r.hub.Broadcast("job.updated", job)

	for i, step := range steps {
		if ctx.Err() != nil {
			r.finishCancelled(&job, i)
			return
		}
		stepStart := time.Now().UTC()
		job.CurrentStep = i + 1
		job.Steps[i].Status = "running"
		job.Steps[i].StartedAt = &stepStart
		job, _ = r.store.UpdateJob(ctx, job)
		r.hub.Broadcast("job.updated", job)
		r.log(ctx, job.ID, i, "info", fmt.Sprintf("Step %d/%d: %s", i+1, len(steps), job.Steps[i].Label))

		msg, err := r.runStep(ctx, job.ID, i, step, userID, userEmail)
		stepEnd := time.Now().UTC()

		if ctx.Err() != nil {
			r.finishCancelled(&job, i)
			return
		}
		if err != nil {
			job.Steps[i].Status = "failed"
			job.Steps[i].Message = err.Error()
			job.Steps[i].CompletedAt = &stepEnd
			for j := i + 1; j < len(job.Steps); j++ {
				job.Steps[j].Status = "skipped"
			}
			job.Status = "failed"
			job.ErrorMessage = err.Error()
			job.CompletedAt = &stepEnd
			updated, _ := r.store.UpdateJob(context.Background(), job)
			r.log(context.Background(), job.ID, i, "error", "Failed: "+err.Error())
			r.hub.Broadcast("job.updated", updated)
			return
		}

		job.Steps[i].Status = "succeeded"
		job.Steps[i].Message = msg
		job.Steps[i].CompletedAt = &stepEnd
		job, _ = r.store.UpdateJob(ctx, job)
		r.log(ctx, job.ID, i, "info", msg)
		r.hub.Broadcast("job.updated", job)
	}

	doneAt := time.Now().UTC()
	job.Status = "succeeded"
	job.CompletedAt = &doneAt
	updated, _ := r.store.UpdateJob(context.Background(), job)
	r.log(context.Background(), job.ID, -1, "info", "Workflow completed successfully")
	r.hub.Broadcast("job.updated", updated)
}

func (r *Runner) finishCancelled(job *model.Job, fromIdx int) {
	// If Cancel() already wrote cancelled status, avoid clobbering its error message.
	cur, err := r.store.GetJob(context.Background(), job.ID)
	if err == nil && cur.Status == "cancelled" {
		return
	}
	now := time.Now().UTC()
	for j := fromIdx; j < len(job.Steps); j++ {
		if job.Steps[j].Status == "pending" || job.Steps[j].Status == "running" {
			job.Steps[j].Status = "skipped"
			job.Steps[j].Message = "Cancelled"
			job.Steps[j].CompletedAt = &now
		}
	}
	job.Status = "cancelled"
	if job.ErrorMessage == "" {
		job.ErrorMessage = "Cancelled"
	}
	job.CompletedAt = &now
	updated, _ := r.store.UpdateJob(context.Background(), *job)
	r.hub.Broadcast("job.updated", updated)
}

func (r *Runner) runStep(ctx context.Context, jobID string, stepIdx int, step model.WorkflowStep, userID *string, userEmail string) (string, error) {
	switch step.Type {
	case "delay":
		timer := time.NewTimer(time.Duration(step.DelaySeconds) * time.Second)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-timer.C:
			return fmt.Sprintf("Waited %ds", step.DelaySeconds), nil
		}

	case "notify":
		payload := map[string]any{
			"title":     "Orbit Workflow",
			"message":   step.Message,
			"job_id":    jobID,
			"timestamp": time.Now().UTC(),
		}
		r.hub.Broadcast("notification.created", payload)
		if r.cfg.NotifyWebhookURL != "" {
			if err := r.postWebhook(ctx, payload); err != nil {
				r.log(ctx, jobID, stepIdx, "warn", "Webhook delivery failed (in-app notification still sent): "+err.Error())
				return "In-app notification sent (webhook failed)", nil
			}
			return "Notification sent (in-app + webhook)", nil
		}
		return "Notification sent", nil

	case "wake_device":
		dev, err := r.store.GetDevice(ctx, step.DeviceID)
		if err != nil {
			return "", fmt.Errorf("device %s not found", step.DeviceID)
		}
		if r.hub.IsAgentConnected(dev.ID) {
			return dev.Name + " is already online", nil
		}
		res, err := (&wake.Dispatcher{Store: r.store, Hub: r.hub, Sender: r.wol, Broadcast: r.cfg.WolBroadcast, Port: r.cfg.WolPort}).Wake(ctx, dev, userID, userEmail)
		if err != nil {
			return "", fmt.Errorf("wake %q: %w", dev.Name, err)
		}
		return fmt.Sprintf("Magic packet sent to %s (%s -> %s); awaiting reconnect", dev.Name, res.Request.MACAddress, res.Request.BroadcastAddress), nil

	case "wait_for_online":
		dev, err := r.store.GetDevice(ctx, step.DeviceID)
		if err != nil {
			return "", fmt.Errorf("device %s not found", step.DeviceID)
		}
		if dev.IsDemo {
			return "", errors.New("wait_for_online is disabled for demo devices")
		}
		if r.hub.IsAgentConnected(dev.ID) {
			return fmt.Sprintf("%s agent is already online", dev.Name), nil
		}
		timeoutSec := step.TimeoutSeconds
		if timeoutSec <= 0 {
			timeoutSec = 90
		}
		deadline := time.NewTimer(time.Duration(timeoutSec) * time.Second)
		poll := time.NewTicker(500 * time.Millisecond)
		defer deadline.Stop()
		defer poll.Stop()
		start := time.Now()
		for {
			select {
			case <-ctx.Done():
				return "", ctx.Err()
			case <-deadline.C:
				return "", fmt.Errorf("timed out after %ds waiting for %s agent to connect", timeoutSec, dev.Name)
			case <-poll.C:
				if r.hub.IsAgentConnected(dev.ID) {
					return fmt.Sprintf("%s agent connected after %ds", dev.Name, int(time.Since(start).Seconds())), nil
				}
			}
		}

	case "wait_for_service":
		return r.waitForService(ctx, step)

	case "sleep_when_idle":
		return r.sleepWhenIdle(ctx, jobID, stepIdx, step, userID, userEmail)

	case "device_action", "service_action":
		return r.runAgentAction(ctx, step, userID, userEmail)

	default:
		return "", fmt.Errorf("unsupported step type %q", step.Type)
	}
}

func (r *Runner) runAgentAction(ctx context.Context, step model.WorkflowStep, userID *string, userEmail string) (string, error) {
	dev, err := r.store.GetDevice(ctx, step.DeviceID)
	if err != nil {
		return "", fmt.Errorf("device %s not found", step.DeviceID)
	}
	if dev.IsDemo {
		return "", errors.New("actions are disabled for demo devices")
	}
	if !r.hub.IsAgentConnected(dev.ID) {
		return "", fmt.Errorf("%s agent is offline", dev.Name)
	}
	def, ok := actions.Lookup(step.ActionType)
	if !ok {
		return "", fmt.Errorf("action %q is not allowlisted", step.ActionType)
	}
	if def.ID != "ping_agent" && !slices.Contains(dev.Capabilities.Actions, def.ID) {
		return "", fmt.Errorf("%s agent has not enabled %q", dev.Name, def.ID)
	}

	var paramsRaw json.RawMessage
	if def.ServiceAction {
		p := actions.ServiceParams{Service: step.Service, Target: step.Target}
		if err := actions.ValidateServiceParams(def.ID, p); err != nil {
			return "", err
		}
		paramsRaw, _ = json.Marshal(p)
	}

	created, err := r.store.CreateDeviceAction(ctx, model.DeviceAction{
		DeviceID:          dev.ID,
		ActionType:        def.ID,
		RequestedByUserID: userID,
		RequestedByEmail:  userEmail,
		Params:            paramsRaw,
		Status:            "dispatched",
		Message:           "Dispatched by workflow",
	})
	if err != nil {
		return "", err
	}
	r.hub.Broadcast("action.updated", created)

	if def.ID == "ping_agent" {
		rtt, err := r.hub.PingAgent(ctx, dev.ID, created.ID, 5*time.Second)
		if err != nil {
			comp, _ := r.store.CompleteDeviceAction(context.Background(), created.ID, "timeout", err.Error(), nil)
			r.hub.Broadcast("action.updated", comp)
			return "", err
		}
		ms := rtt.Milliseconds()
		msg := "Pong received in " + strconv.FormatInt(ms, 10) + " ms"
		comp, _ := r.store.CompleteDeviceAction(context.Background(), created.ID, "succeeded", msg, &ms)
		r.hub.Broadcast("action.updated", comp)
		return msg, nil
	}

	sendParams := json.RawMessage(`{}`)
	if len(paramsRaw) > 0 {
		sendParams = paramsRaw
	}
	if err := r.hub.SendToAgent(ctx, dev.ID, map[string]any{
		"type":      "action_request",
		"id":        created.ID,
		"timestamp": time.Now().UTC(),
		"payload": map[string]any{
			"action_id":   created.ID,
			"action_type": def.ID,
			"params":      sendParams,
		},
	}); err != nil {
		comp, _ := r.store.CompleteDeviceAction(context.Background(), created.ID, "failed", err.Error(), nil)
		r.hub.Broadcast("action.updated", comp)
		return "", err
	}

	// Wait for real agent completion result.
	deadline := time.NewTimer(2 * time.Minute)
	poll := time.NewTicker(250 * time.Millisecond)
	defer deadline.Stop()
	defer poll.Stop()
	for {
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-deadline.C:
			comp, _ := r.store.CompleteDeviceAction(context.Background(), created.ID, "timeout", "Timed out waiting for agent action result", nil)
			r.hub.Broadcast("action.updated", comp)
			return "", errors.New("timed out waiting for agent action result")
		case <-poll.C:
			cur, err := r.store.GetDeviceAction(ctx, created.ID)
			if err != nil {
				continue
			}
			switch cur.Status {
			case "succeeded":
				if cur.Message != "" {
					return cur.Message, nil
				}
				return def.Label + " succeeded", nil
			case "failed", "unsupported", "timeout":
				if cur.Message != "" {
					return "", errors.New(cur.Message)
				}
				return "", fmt.Errorf("%s %s", def.Label, cur.Status)
			}
		}
	}
}

func (r *Runner) postWebhook(ctx context.Context, payload map[string]any) error {
	b, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	reqCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, r.cfg.NotifyWebhookURL, bytes.NewReader(b))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := (&http.Client{Timeout: 5 * time.Second}).Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return fmt.Errorf("webhook returned HTTP %d", resp.StatusCode)
	}
	return nil
}

func (r *Runner) log(ctx context.Context, jobID string, stepIdx int, level, message string) {
	entry, err := r.store.AppendJobLog(ctx, jobID, stepIdx, level, message)
	if err != nil {
		return
	}
	r.hub.Broadcast("job.log", entry)
}

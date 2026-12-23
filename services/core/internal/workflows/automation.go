package workflows

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/vctr/compute-hub/services/core/internal/actions"
	"github.com/vctr/compute-hub/services/core/internal/audit"
	"github.com/vctr/compute-hub/services/core/internal/model"
	"github.com/vctr/compute-hub/services/core/internal/store"
)

// Automations are workflows with a trigger. They run without anybody watching,
// so they are limited to what UnattendedAllowed permits.

const (
	// cooldown bounds how often an event can start the same workflow, which also
	// stops an automation from re-triggering itself forever.
	cooldown = 10 * time.Minute
	// settle ignores events right after a start, when every agent reconnects.
	settle = 2 * time.Minute
	// offlineAfter separates a device that went away from one that reconnects.
	offlineAfter = time.Minute
	dailyGrace   = 5 * time.Minute
)

// UnattendedAllowed reports whether steps may run without a person confirming
// each run. Sleep-when-idle qualifies: it checks for use itself, and saving such
// an automation requires confirmation.
func UnattendedAllowed(steps []model.WorkflowStep) bool {
	for _, s := range steps {
		if s.Type == "device_action" || s.Type == "service_action" {
			if def, ok := actions.Lookup(s.ActionType); ok && def.RequiresConfirm {
				return false
			}
		}
	}
	return true
}

func parseClock(s string) (minutes int, ok bool) {
	t, err := time.Parse("15:04", s)
	if err != nil || len(s) != 5 {
		return 0, false
	}
	return t.Hour()*60 + t.Minute(), true
}

// ValidateTrigger checks the shape of a trigger and its conditions.
func ValidateTrigger(tr *model.Trigger, c *model.Conditions) error {
	if tr == nil {
		if c != nil {
			return errors.New("conditions need a trigger")
		}
		return nil
	}
	switch tr.Type {
	case "daily":
		if _, ok := parseClock(tr.Time); !ok {
			return errors.New("trigger time must be HH:MM")
		}
	case "device_online", "device_offline":
		if tr.DeviceID == "" {
			return errors.New("trigger needs a device")
		}
	case "service_stopped":
		if tr.DeviceID == "" {
			return errors.New("trigger needs a device")
		}
		if err := actions.ValidateServiceParams("service_start", actions.ServiceParams{Service: tr.Service, Target: tr.Target}); err != nil {
			return fmt.Errorf("trigger: %w", err)
		}
	default:
		return fmt.Errorf("unknown trigger %q", tr.Type)
	}
	if c == nil {
		return nil
	}
	for _, d := range c.Days {
		if d < 0 || d > 6 {
			return errors.New("condition days must be 0 (Sunday) to 6")
		}
	}
	if (c.From == "") != (c.To == "") {
		return errors.New("a time window needs both from and to")
	}
	if c.From != "" {
		_, okFrom := parseClock(c.From)
		_, okTo := parseClock(c.To)
		if !okFrom || !okTo {
			return errors.New("time window must be HH:MM")
		}
	}
	return nil
}

// conditionsMet evaluates everything but the online check, which needs the hub.
func conditionsMet(c *model.Conditions, now time.Time) bool {
	if c == nil {
		return true
	}
	if len(c.Days) > 0 && !slices.Contains(c.Days, int(now.Weekday())) {
		return false
	}
	if c.From == "" {
		return true
	}
	from, _ := parseClock(c.From)
	to, _ := parseClock(c.To)
	cur := now.Hour()*60 + now.Minute()
	if from <= to {
		return cur >= from && cur < to
	}
	return cur >= from || cur < to
}

// dailyDue is true shortly after the configured time, once: a run (or an edit)
// after that time today has already moved updated_at past it.
func dailyDue(at string, updatedAt, now time.Time) bool {
	m, ok := parseClock(at)
	if !ok {
		return false
	}
	fire := time.Date(now.Year(), now.Month(), now.Day(), m/60, m%60, 0, 0, now.Location())
	return !now.Before(fire) && now.Sub(fire) < dailyGrace && updatedAt.Before(fire)
}

// fire starts a triggered workflow if its conditions and limits allow it.
func (r *Runner) fire(ctx context.Context, wf model.Workflow) {
	now := time.Now()
	if !conditionsMet(wf.Conditions, now) {
		return
	}
	if c := wf.Conditions; c != nil && c.DeviceOnline != "" && !r.hub.IsAgentConnected(c.DeviceOnline) {
		return
	}
	if !UnattendedAllowed(wf.Steps) || r.isRunning(wf.ID) {
		return
	}
	if wf.Trigger.Type != "daily" && wf.LastRunAt != nil && now.Sub(*wf.LastRunAt) < cooldown {
		return
	}
	_ = r.store.MarkWorkflowTriggered(ctx, wf.ID, now.UTC(), nil)
	// The jobs table only knows "manual" and "schedule"; the requester tells
	// automations apart from intervals.
	job, err := r.EnqueueWorkflow(ctx, wf, "schedule", nil, "automation")
	if err != nil {
		r.logger.Warn("automation could not start", "workflow_id", wf.ID, "error", err)
		return
	}
	r.audit.Record(ctx, audit.Entry{
		ActorType: "system", ActorEmail: "automation", Action: "workflow.triggered_run",
		ResourceType: "job", ResourceID: job.ID, Outcome: "success",
		Details: map[string]any{"workflow_id": wf.ID, "workflow_name": wf.Name, "trigger": wf.Trigger.Type},
	})
}

func (r *Runner) triggered(ctx context.Context, match func(model.Trigger) bool) {
	list, err := r.store.ListTriggeredWorkflows(ctx)
	if err != nil {
		r.logger.Warn("automation query failed", "error", err)
		return
	}
	for _, wf := range list {
		if match(*wf.Trigger) {
			r.fire(ctx, wf)
		}
	}
}

func (r *Runner) tickDaily(ctx context.Context) {
	now := time.Now()
	list, err := r.store.ListTriggeredWorkflows(ctx)
	if err != nil {
		return
	}
	for _, wf := range list {
		if wf.Trigger.Type == "daily" && dailyDue(wf.Trigger.Time, wf.UpdatedAt, now) {
			r.fire(ctx, wf)
		}
	}
}

// DeviceConnected is called when an agent connects.
func (r *Runner) DeviceConnected(ctx context.Context, deviceID string) {
	r.mu.Lock()
	away, wasAway := r.offline[deviceID]
	if wasAway {
		away.Stop()
		delete(r.offline, deviceID)
	}
	r.mu.Unlock()
	// Still pending means it was only gone briefly.
	if wasAway || time.Since(r.started) < r.Settle {
		return
	}
	r.triggered(ctx, func(t model.Trigger) bool { return t.Type == "device_online" && t.DeviceID == deviceID })
}

// DeviceDisconnected is called when an agent's connection ends.
func (r *Runner) DeviceDisconnected(deviceID string) {
	if time.Since(r.started) < r.Settle {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if old, ok := r.offline[deviceID]; ok {
		old.Stop()
	}
	r.offline[deviceID] = time.AfterFunc(r.OfflineAfter, func() {
		r.mu.Lock()
		delete(r.offline, deviceID)
		r.mu.Unlock()
		if r.hub.IsAgentConnected(deviceID) {
			return
		}
		r.triggered(context.Background(), func(t model.Trigger) bool { return t.Type == "device_offline" && t.DeviceID == deviceID })
	})
}

// ObserveHeartbeat fires service_stopped triggers on a running -> stopped change.
func (r *Runner) ObserveHeartbeat(ctx context.Context, dev model.Device) {
	list, err := r.store.ListTriggeredWorkflows(ctx)
	if err != nil {
		return
	}
	stopped := map[string]bool{}
	for _, wf := range list {
		t := wf.Trigger
		if t.Type != "service_stopped" || t.DeviceID != dev.ID {
			continue
		}
		key := strings.Join([]string{dev.ID, t.Service, t.Target}, "|")
		fired, seen := stopped[key]
		if !seen {
			running, known := store.ServiceState(dev, t.Service, t.Target)
			if !known {
				continue
			}
			r.mu.Lock()
			fired = r.running[key] && !running
			r.running[key] = running
			r.mu.Unlock()
			stopped[key] = fired
		}
		if fired {
			r.fire(ctx, wf)
		}
	}
}

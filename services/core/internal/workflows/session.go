package workflows

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/vctr/compute-hub/services/core/internal/model"
	"github.com/vctr/compute-hub/services/core/internal/store"
)

// The two steps that turn a workflow into an on-demand session: wait until the
// started program really runs, and put the device back to sleep once nobody
// uses it.

const (
	busyCPUPercent = 25.0
	maxSession     = 12 * 60 // in IdleUnit
)

// waitForService succeeds when the agent reports the service as running.
func (r *Runner) waitForService(ctx context.Context, step model.WorkflowStep) (string, error) {
	timeout := time.Duration(step.TimeoutSeconds) * time.Second
	if timeout <= 0 {
		timeout = 2 * time.Minute
	}
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	poll := time.NewTicker(r.servicePoll)
	defer poll.Stop()
	start := time.Now()
	for {
		dev, err := r.store.GetDevice(ctx, step.DeviceID)
		if err != nil {
			return "", fmt.Errorf("device %s not found", step.DeviceID)
		}
		if running, _ := store.ServiceState(dev, step.Service, step.Target); running && r.hub.IsAgentConnected(dev.ID) {
			return fmt.Sprintf("Running on %s after %ds", dev.Name, int(time.Since(start).Seconds())), nil
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-deadline.C:
			return "", fmt.Errorf("not running on %s after %ds", dev.Name, int(timeout.Seconds()))
		case <-poll.C:
		}
	}
}

// inUse reports why a device counts as busy, or "" when it looks unused.
func inUse(dev model.Device, remoteConnections int) string {
	if remoteConnections > 0 {
		return "a remote connection is open"
	}
	if m := dev.Metrics; m != nil && m.CPUUsagePercent != nil && *m.CPUUsagePercent >= busyCPUPercent {
		return fmt.Sprintf("CPU at %.0f%%", *m.CPUUsagePercent)
	}
	return ""
}

// sleepWhenIdle waits until the device has been unused for the whole period and
// then sends the normal sleep action. It can only err on the side of staying
// awake: any remote connection, CPU load or recent keyboard input restarts the
// count, and it never sleeps sooner than the period after this step started.
func (r *Runner) sleepWhenIdle(ctx context.Context, jobID string, stepIdx int, step model.WorkflowStep, userID *string, userEmail string) (string, error) {
	dev, err := r.store.GetDevice(ctx, step.DeviceID)
	if err != nil {
		return "", fmt.Errorf("device %s not found", step.DeviceID)
	}
	if dev.IsDemo {
		return "", errors.New("actions are disabled for demo devices")
	}
	if !r.hub.IsAgentConnected(dev.ID) {
		return dev.Name + " is already offline, nothing to do", nil
	}
	if !slices.Contains(dev.Capabilities.Actions, "sleep") {
		return "", fmt.Errorf("%s agent has not enabled sleep (--allow-power-actions)", dev.Name)
	}
	need := time.Duration(step.IdleMinutes) * r.IdleUnit
	start := time.Now()
	quietSince := start
	last := ""
	tick := time.NewTicker(r.SampleEvery)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-tick.C:
		}
		dev, err = r.store.GetDevice(ctx, step.DeviceID)
		if err != nil {
			return "", fmt.Errorf("device %s not found", step.DeviceID)
		}
		if !r.hub.IsAgentConnected(dev.ID) {
			return dev.Name + " went offline on its own", nil
		}
		remote := 0
		if r.RemoteUse != nil {
			remote = r.RemoteUse(dev.ID)
		}
		why := inUse(dev, remote)
		if m := dev.Metrics; why == "" && m != nil && m.UserIdleSeconds != nil && time.Duration(*m.UserIdleSeconds)*time.Second < r.SampleEvery {
			why = "keyboard or mouse in use"
		}
		if why != "" {
			quietSince = time.Now()
			if why != last {
				r.log(ctx, jobID, stepIdx, "info", "Staying awake: "+why)
				last = why
			}
		}
		inputIdle := true
		if m := dev.Metrics; m != nil && m.UserIdleSeconds != nil {
			// The agent's own count, scaled like the period itself.
			inputIdle = time.Duration(*m.UserIdleSeconds)*(r.IdleUnit/60) >= need
		}
		if why == "" && inputIdle && time.Since(quietSince) >= need {
			msg, err := r.runAgentAction(ctx, model.WorkflowStep{DeviceID: dev.ID, ActionType: "sleep"}, userID, userEmail)
			if err != nil {
				return "", err
			}
			return fmt.Sprintf("Idle for %d min. %s", step.IdleMinutes, msg), nil
		}
		if time.Since(start) >= maxSession*r.IdleUnit {
			return fmt.Sprintf("%s was still in use after 12 hours and was left awake", dev.Name), nil
		}
	}
}

// SleepWhenIdle starts a job that puts a device to sleep once it is unused.
// Orbit uses it for devices it woke itself; the job can be cancelled.
func (r *Runner) SleepWhenIdle(ctx context.Context, deviceID string, minutes int) error {
	_, err := r.EnqueueWorkflow(ctx, model.Workflow{Name: "Sleep after CI", Steps: []model.WorkflowStep{{
		Type: "sleep_when_idle", Label: fmt.Sprintf("Sleep after %d idle min", minutes), DeviceID: deviceID, IdleMinutes: minutes,
	}}}, "schedule", nil, "ci")
	return err
}

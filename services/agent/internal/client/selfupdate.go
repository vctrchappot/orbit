package client

import (
	"context"
	"encoding/json"
	"errors"
	"runtime"
	"slices"
	"sync"
	"time"

	"github.com/vctr/compute-hub/services/agent/internal/actions"
	"github.com/vctr/compute-hub/services/agent/internal/config"
	"github.com/vctr/compute-hub/services/agent/internal/metrics"
	"github.com/vctr/compute-hub/services/agent/internal/update"
)

// ErrRestart asks the caller to re-execute the (swapped or restored) binary.
var ErrRestart = errors.New("agent restart required")

const (
	confirmTimeout = 3 * time.Minute
	maxAttempts    = 3
)

// SelfUpdateAllowed reports whether this install opted in and can replace itself.
func SelfUpdateAllowed(cfg config.Config, exe string) bool {
	if !cfg.AllowSelfUpdate || exe == "" {
		return false
	}
	_, err := update.ParsePublicKey(cfg.UpdatePublicKey)
	return err == nil && update.CanWrite(exe)
}

// selfUpdate is the per-process update state of a Runner.
type selfUpdate struct {
	exe       string
	statePath string

	mu      sync.Mutex
	busy    bool
	restart bool
	watch   *time.Timer
	stop    context.CancelFunc
}

// EnableSelfUpdate supplies the running binary and state file locations.
func (r *Runner) EnableSelfUpdate(exe, statePath string) {
	r.upd.exe, r.upd.statePath = exe, statePath
}

func (r *Runner) capabilities() metrics.Capabilities {
	caps := BuildCapabilities(r.cfg.AllowPowerActions, r.cfg.AllowServiceControl, r.browser)
	if SelfUpdateAllowed(r.cfg, r.upd.exe) {
		caps.Actions = append(caps.Actions, update.ActionType)
	}
	return caps
}

func (r *Runner) restartRequested() bool {
	r.upd.mu.Lock()
	defer r.upd.mu.Unlock()
	return r.upd.restart
}

// resumeUpdate runs at startup. A freshly installed version gets a limited number
// of starts and limited time to reach the control plane before it is undone.
func (r *Runner) resumeUpdate() {
	p := update.Load(r.upd.statePath)
	if p == nil || p.RolledBack {
		return
	}
	if AgentVersion != p.To {
		p.RolledBack, p.Reason = true, "the new version was not installed completely"
		_ = update.Restore(*p)
		_ = update.Save(r.upd.statePath, *p)
		return
	}
	p.Attempts++
	_ = update.Save(r.upd.statePath, *p)
	if p.Attempts > maxAttempts {
		r.rollback("the new version kept restarting before it could connect")
		return
	}
	r.upd.mu.Lock()
	defer r.upd.mu.Unlock()
	r.upd.watch = time.AfterFunc(confirmTimeout, func() {
		r.rollback("the new version did not reach the control plane in time")
	})
}

func (r *Runner) rollback(reason string) {
	r.upd.mu.Lock()
	defer r.upd.mu.Unlock()
	p := update.Load(r.upd.statePath)
	if p == nil || p.RolledBack {
		return
	}
	r.logger.Error("rolling back agent update", "to", p.From, "reason", reason)
	if err := update.Restore(*p); err != nil {
		r.logger.Error("rollback failed", "error", err)
		return
	}
	p.RolledBack, p.Reason = true, reason
	_ = update.Save(r.upd.statePath, *p)
	r.upd.restart = true
	r.upd.stop()
}

// reportUpdate tells the control plane how a pending update ended, once connected.
func (r *Runner) reportUpdate(send func(actions.Result) error) {
	r.upd.mu.Lock()
	defer r.upd.mu.Unlock()
	p := update.Load(r.upd.statePath)
	if p == nil || r.upd.busy || r.upd.restart {
		return
	}
	if r.upd.watch != nil {
		r.upd.watch.Stop()
	}
	res := actions.Result{
		ActionID: p.ActionID, ActionType: update.ActionType,
		Status: "succeeded", Message: "Updated " + p.From + " → " + p.To,
		DurationMs: time.Since(p.StartedAt).Milliseconds(),
	}
	if p.RolledBack || AgentVersion != p.To {
		res.Status, res.Message = "failed", "Update to "+p.To+" was rolled back: "+p.Reason
	}
	if err := send(res); err == nil {
		update.Cleanup(r.upd.statePath, *p)
	}
}

// startUpdate installs a release in the background. On success the connection is
// closed and the new binary reports the result after it reconnects.
func (r *Runner) startUpdate(ctx context.Context, actionID string, caps metrics.Capabilities, send func(actions.Result) error, progress func(string)) {
	fail := func(status, msg string) {
		_ = send(actions.Result{ActionID: actionID, ActionType: update.ActionType, Status: status, Message: msg})
	}
	if !slices.Contains(caps.Actions, update.ActionType) {
		fail("unsupported", "Self-update is not enabled on this agent (configure --allow-self-update=true --update-key=…)")
		return
	}
	key, err := update.ParsePublicKey(r.cfg.UpdatePublicKey)
	if err != nil {
		fail("failed", err.Error())
		return
	}
	// Restarting would kill the containers of running jobs.
	if len(r.ci.Running()) > 0 {
		fail("failed", "CI jobs are running on this device; update it when they are done")
		return
	}
	r.upd.mu.Lock()
	if r.upd.busy {
		r.upd.mu.Unlock()
		fail("failed", "An update is already being installed")
		return
	}
	r.upd.busy = true
	r.upd.mu.Unlock()

	go func() {
		p, err := update.Installer{
			Source:    update.HTTPSource{ServerURL: r.cfg.ServerURL, Token: r.cfg.AgentToken},
			PublicKey: key, Current: AgentVersion, Exe: r.upd.exe,
			OS: runtime.GOOS, Arch: runtime.GOARCH, StatePath: r.upd.statePath, Progress: progress,
		}.Install(ctx, actionID)
		r.upd.mu.Lock()
		r.upd.busy = false
		r.upd.restart = err == nil
		r.upd.mu.Unlock()
		if err != nil {
			r.logger.Warn("agent update failed", "error", err)
			fail("failed", err.Error())
			return
		}
		r.logger.Info("agent update installed; restarting", "from", p.From, "to", p.To)
		r.upd.stop()
	}()
}

// actionResultEnvelope wraps a result for the agent protocol.
func actionResultEnvelope(res actions.Result) envelope {
	raw, _ := json.Marshal(res)
	return envelope{Type: "action_result", ID: res.ActionID, Timestamp: time.Now().UTC(), Payload: raw}
}

func actionProgressEnvelope(actionID, message string) envelope {
	raw, _ := json.Marshal(map[string]string{"action_id": actionID, "message": message})
	return envelope{Type: "action_progress", ID: actionID, Timestamp: time.Now().UTC(), Payload: raw}
}

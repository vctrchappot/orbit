package actions

import (
	"context"
	"slices"
	"time"
)

type Result struct {
	ActionID   string `json:"action_id"`
	ActionType string `json:"action_type"`
	Status     string `json:"status"` // "succeeded" | "failed" | "unsupported"
	Message    string `json:"message"`
	DurationMs int64  `json:"duration_ms"`
}

// Allow are the local opt-ins that widen the allowlist.
type Allow struct {
	Power  bool // --allow-power-actions
	Unlock bool // --allow-unlock
}

const msgUnlockDisabled = "Unlocking is disabled on this agent (enable with --allow-unlock)"

const msgPowerDisabled = "Power actions are disabled on this agent (enable with --allow-power-actions)"

var powerActions = []string{"sleep", "restart", "shutdown"}

var screenActions = []string{"lock_screen", "wake_screen", "unlock_screen"}

// SupportedActions is the agent-side allowlist advertised to the control plane.
// Power actions appear only when the operator opted in locally AND this host can
// genuinely perform them (e.g. S3 sleep is absent on Modern Standby PCs).
func SupportedActions(allow Allow) []string {
	list := []string{"ping_agent", "refresh_metrics"}
	if platformSupportsLock() {
		list = append(list, "lock_screen")
	}
	if platformSupportsScreenWake() {
		list = append(list, "wake_screen")
	}
	if allow.Unlock && platformSupportsUnlock() {
		list = append(list, "unlock_screen")
	}
	if allow.Power {
		list = append(list, platformPowerActions()...)
	}
	return list
}

// Execute runs an allowlisted action. Anything not advertised by SupportedActions
// is rejected before reaching platform code, so the control plane can never widen
// what the agent will do.
func Execute(ctx context.Context, actionID, actionType string, allow Allow, onBeforeSleep func()) Result {
	start := time.Now()
	var status, msg string
	switch {
	case slices.Contains(SupportedActions(allow), actionType):
		status, msg = executePlatform(ctx, actionType, onBeforeSleep)
	case slices.Contains(powerActions, actionType) && !allow.Power:
		status, msg = "unsupported", msgPowerDisabled
	case actionType == "unlock_screen" && platformSupportsUnlock() && !allow.Unlock:
		status, msg = "unsupported", msgUnlockDisabled
	case slices.Contains(powerActions, actionType) || slices.Contains(screenActions, actionType):
		status, msg = "unsupported", "Action '"+actionType+"' is not supported on this device"
	default:
		status, msg = "unsupported", "Action is not in the agent allowlist"
	}
	return Result{
		ActionID:   actionID,
		ActionType: actionType,
		Status:     status,
		Message:    msg,
		DurationMs: time.Since(start).Milliseconds(),
	}
}

// ScreenLocked says whether the screen of this device is locked, or nil when the
// system does not tell. The dashboard types a password only into a locked screen.
func ScreenLocked(ctx context.Context) *bool {
	c, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	state := screenLock(c)
	if state == lockUnknown {
		return nil
	}
	locked := state == lockOn
	return &locked
}

// WakeScreen turns the display on for somebody who is about to look at it
// remotely. It never unlocks and does nothing where it is not supported.
func WakeScreen(ctx context.Context) {
	if platformSupportsScreenWake() {
		_, _ = executePlatform(ctx, "wake_screen", nil)
	}
}

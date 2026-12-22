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

const msgPowerDisabled = "Power actions are disabled on this agent (enable with --allow-power-actions)"

var powerActions = []string{"sleep", "restart", "shutdown"}

// SupportedActions is the agent-side allowlist advertised to the control plane.
// Power actions appear only when the operator opted in locally AND this host can
// genuinely perform them (e.g. S3 sleep is absent on Modern Standby PCs).
func SupportedActions(allowPower bool) []string {
	list := []string{"ping_agent", "refresh_metrics"}
	if platformSupportsLock() {
		list = append(list, "lock_screen")
	}
	if allowPower {
		list = append(list, platformPowerActions()...)
	}
	return list
}

// Execute runs an allowlisted action. Anything not advertised by SupportedActions
// is rejected before reaching platform code, so the control plane can never widen
// what the agent will do.
func Execute(ctx context.Context, actionID, actionType string, allowPower bool, onBeforeSleep func()) Result {
	start := time.Now()
	var status, msg string
	switch {
	case slices.Contains(SupportedActions(allowPower), actionType):
		status, msg = executePlatform(ctx, actionType, onBeforeSleep)
	case slices.Contains(powerActions, actionType) && !allowPower:
		status, msg = "unsupported", msgPowerDisabled
	case slices.Contains(powerActions, actionType) || actionType == "lock_screen":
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

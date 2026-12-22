//go:build !darwin && !linux && !windows

package actions

import "context"

func platformSupportsLock() bool     { return false }
func platformPowerActions() []string { return nil }

func executePlatform(_ context.Context, actionType string, _ func()) (string, string) {
	return "unsupported", "Action '" + actionType + "' is not implemented for this platform"
}

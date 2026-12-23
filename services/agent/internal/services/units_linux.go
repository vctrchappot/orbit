//go:build linux

package services

import (
	"context"
	"strings"
	"time"

	"github.com/vctr/compute-hub/services/agent/internal/sysexec"
)

// unitState looks at the user's units first, then at system units (read-only).
func unitState(ctx context.Context, unit string) string {
	for _, scope := range [][]string{{"--user"}, {}} {
		out, _ := sysexec.Output(ctx, 8*time.Second, "systemctl", append(scope, "show", "-p", "LoadState,ActiveState", "--", unit)...)
		if strings.Contains(out, "LoadState=loaded") {
			if strings.Contains(out, "ActiveState=active") {
				return StatusRunning
			}
			return StatusStopped
		}
	}
	return StatusNotInstalled
}

func unitControl(ctx context.Context, unit, op string) error {
	_, err := sysexec.Output(ctx, 60*time.Second, "systemctl", "--user", op, "--", unit)
	return err
}

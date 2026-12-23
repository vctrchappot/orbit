//go:build windows

package services

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/vctr/compute-hub/services/agent/internal/sysexec"
)

func unitState(ctx context.Context, name string) string {
	out, err := sysexec.Output(ctx, 8*time.Second, "sc", "query", name)
	switch {
	case err != nil:
		return StatusNotInstalled
	case strings.Contains(out, "RUNNING"):
		return StatusRunning
	}
	return StatusStopped
}

func unitControl(ctx context.Context, name, op string) error {
	if _, err := sysexec.Output(ctx, 60*time.Second, "sc", op, name); err != nil {
		// The agent runs as a normal user on purpose.
		return errors.New("Windows refused; controlling this service needs administrator rights: " + err.Error())
	}
	return nil
}

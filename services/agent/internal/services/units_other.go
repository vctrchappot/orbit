//go:build !linux && !darwin && !windows

package services

import (
	"context"
	"errors"
)

func unitState(context.Context, string) string { return StatusUnknown }

func unitControl(context.Context, string, string) error {
	return errors.New("not supported on this system")
}

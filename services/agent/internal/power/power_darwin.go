//go:build darwin

package power

import (
	"context"
	"time"

	"github.com/vctr/compute-hub/services/agent/internal/sysexec"
)

func (m *Meter) readPlatform(ctx context.Context, now time.Time) Reading {
	out, err := sysexec.Output(ctx, 3*time.Second, "ioreg", "-r", "-n", "AppleSmartBattery", "-w", "0")
	if err != nil {
		return Reading{Note: "no_sensor"}
	}
	return m.readApple(out, now)
}

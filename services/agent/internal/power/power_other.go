//go:build !darwin && !linux && !windows

package power

import (
	"context"
	"time"
)

func (m *Meter) readPlatform(context.Context, time.Time) Reading { return Reading{Note: "no_sensor"} }

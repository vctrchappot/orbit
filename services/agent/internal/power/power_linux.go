//go:build linux

package power

import (
	"context"
	"time"
)

func (m *Meter) readPlatform(_ context.Context, now time.Time) Reading {
	return m.readSysfs("/sys", now)
}

//go:build linux

package power

import (
	"context"
	"time"
)

func (m *Meter) readPlatform(_ context.Context, now time.Time) Reading {
	r := m.readSysfs("/sys", now)
	m.linuxInputs(&r, now, "/sys", readTrim("/proc/net/dev"))
	readLid(&r, "/proc/acpi/button/lid")
	return r
}

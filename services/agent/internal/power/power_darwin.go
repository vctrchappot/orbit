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
	r := m.readApple(out, now)
	if out != "" {
		r.Chassis = "laptop"
	}
	io, _ := sysexec.Output(ctx, time.Second, "iostat", "-Id", "disk0")
	net, _ := sysexec.Output(ctx, time.Second, "netstat", "-ibn")
	m.macInputs(&r, now, io, net)
	panel, _ := sysexec.Output(ctx, time.Second, "ioreg", "-r", "-c", "IOMobileFramebuffer", "-d", "1", "-w", "0")
	macDisplay(&r, panel)
	return r
}

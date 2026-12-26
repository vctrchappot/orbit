package services

import (
	"context"
	"os"
	"time"

	"github.com/vctr/compute-hub/services/agent/internal/sysexec"
)

// systemUnitsNow asks systemd and the kernel. Ports are missing on a kernel that
// does not name the control group of a socket; the services are shown anyway.
func systemUnitsNow(ctx context.Context) ([]Unit, map[string][]Port, bool) {
	show := func(user bool) []Unit {
		// env gives dates that can be read whatever the language and time zone are.
		args := []string{"LC_ALL=C", "TZ=UTC", "systemctl"}
		if user {
			args = append(args, "--user")
		}
		out, err := sysexec.Output(ctx, 6*time.Second, "env", append(args, "show", "*.service",
			"-p", "Id,Description,LoadState,ActiveState,SubState,Type,UnitFileState,FragmentPath,MemoryCurrent,ActiveEnterTimestamp")...)
		if err != nil {
			return nil
		}
		return parseUnits(out, user)
	}
	units := show(false)
	if len(units) == 0 {
		return nil, nil, false // no systemd
	}
	units = append(units, show(true)...)
	out, _ := sysexec.Output(ctx, 4*time.Second, "ss", "-ltnHe")
	return units, parseListeners(out, os.Getuid()), true
}

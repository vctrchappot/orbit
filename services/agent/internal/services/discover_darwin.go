package services

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	"github.com/vctr/compute-hub/services/agent/internal/sysexec"
)

// systemUnitsNow asks launchd and the kernel.
func systemUnitsNow(ctx context.Context) ([]Unit, map[string][]Port, bool) {
	run := func(name string, args ...string) (string, error) {
		return sysexec.Output(ctx, 5*time.Second, name, args...)
	}
	system, err := run("/bin/launchctl", "print", "system")
	if err != nil {
		return nil, nil, false
	}
	units, mains := []Unit{}, map[int]string{}
	add := func(out string, user bool, dirs ...string) {
		for _, j := range parseLaunchctl(out) {
			if strings.ContainsRune(j.label, '/') || exists("/System/Library/LaunchDaemons/"+j.label+".plist") || exists("/System/Library/LaunchAgents/"+j.label+".plist") {
				continue
			}
			file := ""
			for _, dir := range dirs {
				if f := filepath.Join(dir, j.label+".plist"); exists(f) {
					file = f
				}
			}
			u, ok := launchUnit(j, user, file != "", func() bool {
				// "true", or how many conditions it has
				v, err := run("/usr/bin/plutil", "-extract", "KeepAlive", "raw", "-o", "-", file)
				return err == nil && v != "false" && v != "0"
			})
			if !ok {
				continue
			}
			units = append(units, u)
			if j.pid > 0 {
				mains[j.pid] = unitKey(u.ID, u.User)
			}
		}
	}
	add(system, false, "/Library/LaunchDaemons")
	if own, err := run("/bin/launchctl", "list"); err == nil {
		home, _ := os.UserHomeDir()
		add(own, true, "/Library/LaunchAgents", filepath.Join(home, "Library/LaunchAgents"))
	}
	ps, _ := run("/usr/bin/env", "LC_ALL=C", "TZ=UTC", "/bin/ps", "-axo", "pid=,ppid=,rss=,lstart=")
	units, ports := withProcs(units, mains, parseProcs(ps), systemListeners(ctx))
	return units, ports, true
}

// systemListeners asks the kernel directly: lsof only knows the processes of the
// own account.
func systemListeners(context.Context) []listener {
	b, err := unix.SysctlRaw("net.inet.tcp.pcblist_n")
	if err != nil {
		return nil
	}
	return parsePcblist(b)
}

func exists(file string) bool {
	_, err := os.Stat(file)
	return err == nil
}

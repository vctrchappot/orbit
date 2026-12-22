//go:build !windows

package main

import (
	"os"
	"syscall"
)

// restartSelf replaces the process image, so launchd and systemd keep tracking
// the same process.
func restartSelf(exe string) error {
	return syscall.Exec(exe, os.Args, os.Environ())
}

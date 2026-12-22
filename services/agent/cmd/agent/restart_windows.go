//go:build windows

package main

import (
	"os"

	"github.com/vctr/compute-hub/services/agent/internal/sysexec"
)

// restartSelf starts the new binary detached; this process then exits. Windows
// cannot replace a process image in place.
func restartSelf(exe string) error {
	return sysexec.StartDetached(exe, os.Args[1:]...)
}

package ci

import (
	"os"
	"os/exec"
	"strconv"
)

// keepAwake stops idle sleep while a job runs. It changes no system setting.
func keepAwake() func() {
	cmd := exec.Command("/usr/bin/caffeinate", "-i", "-w", strconv.Itoa(os.Getpid()))
	if cmd.Start() != nil {
		return func() {}
	}
	return func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }
}

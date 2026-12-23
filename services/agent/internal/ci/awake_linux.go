package ci

import (
	"os/exec"
	"syscall"
)

// keepAwake stops idle sleep while a job runs. If polkit does not allow the
// inhibitor, the job runs without it.
func keepAwake() func() {
	cmd := exec.Command("systemd-inhibit", "--what=idle:sleep", "--who=Orbit", "--why=CI job", "--mode=block", "sleep", "22000")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if cmd.Start() != nil {
		return func() {}
	}
	// The group includes the sleep that systemd-inhibit started.
	return func() { _ = syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM); _ = cmd.Wait() }
}

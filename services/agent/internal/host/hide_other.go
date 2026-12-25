//go:build !windows

package host

import "os/exec"

func hide(*exec.Cmd) {}

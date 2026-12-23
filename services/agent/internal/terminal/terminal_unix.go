//go:build !windows

package terminal

import (
	"os"
	"os/exec"
	"runtime"

	"github.com/creack/pty"
)

type unixSession struct {
	*os.File
	cmd *exec.Cmd
}

func shell() string {
	if s := os.Getenv("SHELL"); s != "" {
		if _, err := os.Stat(s); err == nil {
			return s
		}
	}
	// Service managers often start agents without SHELL.
	candidates := []string{"/bin/bash", "/bin/sh"}
	if runtime.GOOS == "darwin" {
		candidates = []string{"/bin/zsh", "/bin/sh"}
	}
	for _, c := range candidates {
		if _, err := os.Stat(c); err == nil {
			return c
		}
	}
	return "/bin/sh"
}

// Start opens a login shell in the user's home directory.
func Start(cols, rows int) (Session, error) {
	cmd := exec.Command(shell(), "-l")
	cmd.Env = append(os.Environ(), "TERM=xterm-256color", "COLORTERM=truecolor", "LANG=en_US.UTF-8")
	if home, err := os.UserHomeDir(); err == nil {
		cmd.Dir = home
	}
	f, err := pty.StartWithSize(cmd, &pty.Winsize{Cols: uint16(clamp(cols, 80)), Rows: uint16(clamp(rows, 24))})
	if err != nil {
		return nil, err
	}
	return &unixSession{File: f, cmd: cmd}, nil
}

func (s *unixSession) Resize(cols, rows int) error {
	return pty.Setsize(s.File, &pty.Winsize{Cols: uint16(clamp(cols, 80)), Rows: uint16(clamp(rows, 24))})
}

func (s *unixSession) Close() error {
	// Hang up first, like closing a terminal window; kill what ignores it.
	_ = s.File.Close()
	_ = s.cmd.Process.Kill()
	return nil
}

func (s *unixSession) Wait() int {
	_ = s.cmd.Wait()
	return s.cmd.ProcessState.ExitCode()
}

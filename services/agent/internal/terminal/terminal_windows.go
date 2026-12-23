//go:build windows

package terminal

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"sync"

	"github.com/UserExistsError/conpty"
)

type winSession struct {
	*conpty.ConPty
	once sync.Once
}

// Start opens PowerShell in the user's profile folder on a Windows pseudo console.
func Start(cols, rows int) (Session, error) {
	if !conpty.IsConPtyAvailable() {
		return nil, errors.New("this Windows version has no pseudo console (Windows 10 1809 or newer is required)")
	}
	shell := "powershell.exe"
	if p, err := exec.LookPath("pwsh.exe"); err == nil {
		shell = `"` + p + `"`
	}
	opts := []conpty.ConPtyOption{conpty.ConPtyDimensions(clamp(cols, 80), clamp(rows, 24))}
	if home, err := os.UserHomeDir(); err == nil {
		opts = append(opts, conpty.ConPtyWorkDir(home))
	}
	c, err := conpty.Start(shell+" -NoLogo", opts...)
	if err != nil {
		return nil, err
	}
	return &winSession{ConPty: c}, nil
}

func (s *winSession) Resize(cols, rows int) error {
	return s.ConPty.Resize(clamp(cols, 80), clamp(rows, 24))
}

func (s *winSession) Close() error {
	var err error
	s.once.Do(func() { err = s.ConPty.Close() })
	return err
}

func (s *winSession) Wait() int {
	code, err := s.ConPty.Wait(context.Background())
	if err != nil {
		return -1
	}
	return int(code)
}

//go:build windows

package services

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/vctr/compute-hub/services/agent/internal/sysexec"
)

const sshStoppedHint = "OpenSSH Server isn't running (Settings › System › Optional features)"

func ollamaAppPath() string {
	la := os.Getenv("LOCALAPPDATA")
	if la == "" {
		return ""
	}
	p := filepath.Join(la, "Programs", "Ollama", "ollama app.exe")
	if fileExists(p) {
		return p
	}
	return ""
}

func ollamaInstalled() bool {
	if ollamaAppPath() != "" {
		return true
	}
	_, ok := sysexec.FindExe("ollama")
	return ok
}

func ollamaManager(context.Context) (string, string) {
	if ollamaAppPath() != "" {
		return "app", "Managed through the per-user Ollama tray app"
	}
	if ollamaInstalled() {
		return "", "Ollama was found but not the per-user tray app; only model unloading is available."
	}
	return "", ""
}

func ollamaControl(ctx context.Context, mgr, op string) error {
	if mgr != "app" {
		return errors.New("unsupported manager")
	}
	switch op {
	case CtlStart:
		return sysexec.StartDetached(ollamaAppPath())
	case CtlStop:
		// Only this user's own processes can be terminated without elevation.
		_, err1 := sysexec.Output(ctx, 15*time.Second, "taskkill", "/IM", "ollama app.exe", "/T", "/F")
		_, err2 := sysexec.Output(ctx, 15*time.Second, "taskkill", "/IM", "ollama.exe", "/T", "/F")
		if err1 != nil && err2 != nil && !notRunning(err1) && !notRunning(err2) {
			return err1
		}
		return nil
	case CtlRestart:
		if err := ollamaControl(ctx, mgr, CtlStop); err != nil {
			return err
		}
		time.Sleep(2 * time.Second)
		return ollamaControl(ctx, mgr, CtlStart)
	}
	return errors.New("unsupported operation")
}

func notRunning(err error) bool {
	m := strings.ToLower(err.Error())
	return strings.Contains(m, "not found") || strings.Contains(m, "no tasks")
}

func sshInstalled() bool {
	sys := os.Getenv("SystemRoot")
	return sys != "" && fileExists(filepath.Join(sys, "System32", "OpenSSH", "sshd.exe"))
}

func sunshineInstalled() bool {
	pf := os.Getenv("ProgramFiles")
	return pf != "" && fileExists(filepath.Join(pf, "Sunshine", "sunshine.exe"))
}

func ollamaManagedRunning(ctx context.Context, mgr string) (bool, bool) {
	if mgr != "app" {
		return false, false
	}
	out, err := sysexec.Output(ctx, 5*time.Second, "tasklist", "/FI", "IMAGENAME eq ollama app.exe", "/NH")
	if err != nil {
		return false, false
	}
	return strings.Contains(strings.ToLower(out), "ollama app.exe"), true
}

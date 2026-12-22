//go:build !darwin && !linux && !windows

package services

import (
	"context"
	"errors"
)

const sshStoppedHint = "SSH server is not listening on port 22"

func ollamaInstalled() bool                          { return false }
func ollamaManager(context.Context) (string, string) { return "", "" }
func ollamaControl(context.Context, string, string) error {
	return errors.New("unsupported platform")
}
func sshInstalled() bool      { return false }
func sunshineInstalled() bool { return false }

func ollamaManagedRunning(context.Context, string) (bool, bool) { return false, false }

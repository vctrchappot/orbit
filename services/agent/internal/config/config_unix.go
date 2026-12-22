//go:build !windows

package config

import (
	"os"
	"path/filepath"
)

func defaultPath() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return "./agent.json"
	}
	return filepath.Join(home, ".config", "compute-hub", "agent.json")
}

// restrictToOwner enforces 0600 (WriteFile already requests it; this also
// corrects a umask-independent mode on pre-existing files).
func restrictToOwner(path string) error {
	return os.Chmod(path, 0o600)
}

// DefaultLogPath is empty on Unix: LaunchAgent/systemd capture stdout.
func DefaultLogPath() string { return "" }

//go:build !windows

package host

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// A user can put anything where a privileged program looks for their keys.
func TestReadFileWantsARegularFile(t *testing.T) {
	dir := t.TempDir()
	pipe, big, file := filepath.Join(dir, "pipe"), filepath.Join(dir, "big"), filepath.Join(dir, "file")
	if err := syscall.Mkfifo(pipe, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(big, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(big, maxFile+1); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{pipe, big, dir, "/dev/zero"} {
		done := make(chan error, 1)
		go func() { _, err := Real{}.ReadFile(path); done <- err }()
		select {
		case err := <-done:
			if err == nil {
				t.Errorf("%s was read", path)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("reading %s hangs", path)
		}
	}
	if err := os.WriteFile(file, []byte("key"), 0o600); err != nil {
		t.Fatal(err)
	}
	if raw, err := (Real{}).ReadFile(file); err != nil || string(raw) != "key" {
		t.Fatal(string(raw), err)
	}
	if _, err := (Real{}).ReadFile(filepath.Join(dir, "none")); !os.IsNotExist(err) {
		t.Fatal(err)
	}
}

// Package host is the narrow view of a machine that the security code works
// with. Tests replace it, so every platform's logic runs on every OS.
package host

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// System reads and changes one machine. Run never goes through a shell.
type System interface {
	OS() string
	ReadFile(path string) ([]byte, error)
	WriteFile(path string, data []byte, perm os.FileMode) error
	Remove(path string) error
	Glob(pattern string) ([]string, error)
	Exists(path string) bool
	Run(ctx context.Context, name string, args ...string) (string, error)
}

// Real is the machine this process runs on.
type Real struct{}

func (Real) OS() string                            { return runtime.GOOS }
func (Real) Remove(path string) error              { return os.Remove(path) }
func (Real) Glob(pattern string) ([]string, error) { return filepath.Glob(pattern) }
func (Real) Exists(path string) bool               { _, err := os.Stat(path); return err == nil }

// maxFile is far above any file that this code has to read.
const maxFile = 16 << 20

// ReadFile reads regular files only. Some belong to other users, who could put
// a pipe or an endless device there to hold up a privileged reader.
func (Real) ReadFile(path string) ([]byte, error) {
	f, err := openNow(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a regular file", path)
	}
	raw, err := io.ReadAll(io.LimitReader(f, maxFile+1))
	if err == nil && len(raw) > maxFile {
		err = fmt.Errorf("%s is too large", path)
	}
	return raw, err
}

// WriteFile replaces a file in one step, so no reader ever sees half of it. On
// Windows it writes in place, because a new file would lose the access list.
func (Real) WriteFile(path string, data []byte, perm os.FileMode) error {
	if st, err := os.Lstat(path); err == nil {
		if !st.Mode().IsRegular() {
			return fmt.Errorf("%s is not a regular file", path)
		}
		perm = st.Mode().Perm()
	}
	if runtime.GOOS == "windows" {
		return os.WriteFile(path, data, perm)
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".orbit-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, werr := f.Write(data)
	if err := errors.Join(werr, f.Chmod(perm), f.Sync(), f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

// MkdirAll and RemoveAll serve the helper's own directory.
func (Real) MkdirAll(path string) error  { return os.MkdirAll(path, 0o700) }
func (Real) RemoveAll(path string) error { return os.RemoveAll(path) }

const maxOutput = 4 << 20

type limited struct{ bytes.Buffer }

func (l *limited) Write(p []byte) (int, error) {
	if room := maxOutput - l.Len(); room > 0 {
		l.Buffer.Write(p[:min(len(p), room)])
	}
	return len(p), nil
}

// Run starts a program with fixed arguments and a clean, English environment.
func (Real) Run(ctx context.Context, name string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.WaitDelay = 2 * time.Second
	cmd.Env = append(os.Environ(), "LC_ALL=C", "LANG=C")
	hide(cmd)
	var out, errOut limited
	cmd.Stdout, cmd.Stderr = &out, &errOut
	err := cmd.Run()
	if err != nil {
		if msg := strings.TrimSpace(errOut.String()); msg != "" {
			if len(msg) > 500 {
				msg = msg[:500]
			}
			err = fmt.Errorf("%s: %s", filepath.Base(name), msg)
		} else {
			err = fmt.Errorf("%s: %w", filepath.Base(name), err)
		}
	}
	return out.String(), err
}

// Package sysexec runs fixed, allowlisted helper programs (never shell strings).
// It hides console windows on Windows and finds tools that live outside the
// minimal PATH a LaunchAgent, Scheduled Task or systemd --user unit inherits.
package sysexec

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// Command builds an *exec.Cmd for name with args. Arguments are passed as an
// argv array, so no shell ever interprets them.
func Command(ctx context.Context, name string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, name, args...)
	hideWindow(cmd)
	return cmd
}

// Output runs the command with a timeout and returns trimmed combined stdout.
// stderr is returned inside the error for diagnostics.
func Output(ctx context.Context, timeout time.Duration, name string, args ...string) (string, error) {
	return Feed(ctx, timeout, "", name, args...)
}

// Feed is Output with something on standard input. Secrets go this way:
// arguments can be read by every user of the device.
func Feed(ctx context.Context, timeout time.Duration, stdin, name string, args ...string) (string, error) {
	c, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := Command(c, name, args...)
	var stderr strings.Builder
	cmd.Stderr = &stderr
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	out, err := cmd.Output()
	if err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		if errors.Is(c.Err(), context.DeadlineExceeded) {
			msg = "timed out after " + timeout.String()
		}
		return strings.TrimSpace(string(out)), errors.New(firstLine(msg))
	}
	return strings.TrimSpace(string(out)), nil
}

// Pipe runs the command with a stream on either side, for data that does not fit
// into memory. Either stream may be nil.
func Pipe(ctx context.Context, timeout time.Duration, stdin io.Reader, stdout io.Writer, name string, args ...string) error {
	c, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := Command(c, name, args...)
	var stderr strings.Builder
	cmd.Stdin, cmd.Stdout, cmd.Stderr = stdin, stdout, &stderr
	if err := cmd.Run(); err != nil {
		if errors.Is(c.Err(), context.DeadlineExceeded) {
			return errors.New("timed out after " + timeout.String())
		}
		if msg := strings.TrimSpace(stderr.String()); msg != "" {
			return errors.New(firstLine(msg))
		}
		return err
	}
	return nil
}

// FindExe resolves a program on PATH, then in well-known per-OS install
// directories that service-manager PATHs usually omit.
func FindExe(name string) (string, bool) {
	if p, err := exec.LookPath(name); err == nil {
		return p, true
	}
	exeName := name
	if runtime.GOOS == "windows" && !strings.HasSuffix(strings.ToLower(name), ".exe") {
		exeName += ".exe"
	}
	for _, dir := range extraDirs() {
		p := filepath.Join(dir, exeName)
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p, true
		}
	}
	return "", false
}

func extraDirs() []string {
	switch runtime.GOOS {
	case "darwin":
		home, _ := os.UserHomeDir()
		return []string{
			"/opt/homebrew/bin",
			"/usr/local/bin",
			"/Applications/Docker.app/Contents/Resources/bin",
			"/opt/podman/bin",
			filepath.Join(home, ".docker", "bin"),
			"/Applications/Ollama.app/Contents/Resources",
		}
	case "linux":
		home, _ := os.UserHomeDir()
		return []string{"/usr/local/bin", "/usr/bin", "/snap/bin", filepath.Join(home, ".local", "bin")}
	case "windows":
		dirs := []string{}
		if sys := os.Getenv("SystemRoot"); sys != "" {
			dirs = append(dirs, filepath.Join(sys, "System32"))
		}
		if pf := os.Getenv("ProgramFiles"); pf != "" {
			dirs = append(dirs,
				filepath.Join(pf, "NVIDIA Corporation", "NVSMI"),
				filepath.Join(pf, "Docker", "Docker", "resources", "bin"),
			)
		}
		if la := os.Getenv("LOCALAPPDATA"); la != "" {
			dirs = append(dirs, filepath.Join(la, "Programs", "Ollama"))
		}
		return dirs
	}
	return nil
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	if len(s) > 240 {
		s = s[:240] + "…"
	}
	return strings.TrimSpace(s)
}

// StartDetached launches a GUI/background program without waiting for it and
// without tying its lifetime to a context.
func StartDetached(path string, args ...string) error {
	cmd := exec.Command(path, args...)
	hideWindow(cmd)
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}

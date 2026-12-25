//go:build !windows

package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"github.com/vctr/compute-hub/services/agent/internal/helper"
	"github.com/vctr/compute-hub/services/agent/internal/host"
)

const hangup = syscall.SIGHUP

func needAdmin() error {
	if os.Geteuid() != 0 {
		return errors.New("run this with sudo")
	}
	return nil
}

// ask reads from the terminal itself, because stdin may belong to the agent.
func ask(question string) bool {
	tty, err := os.OpenFile("/dev/tty", os.O_RDWR, 0)
	if err != nil {
		return false
	}
	defer tty.Close()
	fmt.Fprintf(tty, "\n%s [y/N] ", question)
	line, _ := bufio.NewReader(tty).ReadString('\n')
	return strings.EqualFold(strings.TrimSpace(line), "y") || strings.EqualFold(strings.TrimSpace(line), "yes")
}

func lookupAccount(name string) (string, int, error) {
	u, err := user.Lookup(name)
	if err != nil {
		return "", 0, fmt.Errorf("--user: %w", err)
	}
	uid, err := strconv.Atoi(u.Uid)
	if err != nil || uid == 0 {
		return "", 0, errors.New("--user must be the ordinary account the agent runs as, not root")
	}
	return u.Username, uid, nil
}

func prepareState(d helper.Dirs) error { return os.MkdirAll(d.State, 0o700) }

// ownDir creates a directory and makes sure that only root can write to it and
// to everything above it. Otherwise a user could swap the program.
func ownDir(dir string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	for d := dir; ; d = filepath.Dir(d) {
		st, err := os.Stat(d)
		if err != nil {
			return err
		}
		owner, ok := st.Sys().(*syscall.Stat_t)
		if !ok || owner.Uid != 0 || (st.Mode().Perm()&0o022 != 0 && st.Mode()&os.ModeSticky == 0) {
			return fmt.Errorf("%s can be changed by others than root, so the helper is not installed there", d)
		}
		if d == "/" {
			return nil
		}
	}
}

func installFiles(cfg helper.Config) error {
	dirs := helper.DefaultDirs()
	program := helper.Program()
	if err := ownDir(filepath.Dir(program)); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(dirs.Config), 0o700); err != nil {
		return err
	}
	if err := prepareState(dirs); err != nil {
		return err
	}
	self, err := os.Executable()
	if err != nil {
		return err
	}
	if self, err = filepath.EvalSymlinks(self); err != nil {
		return err
	}
	if self != program {
		if err := copyProgram(self, program); err != nil {
			return err
		}
	}
	if err := helper.SaveConfig(host.Real{}, dirs.Config, cfg); err != nil {
		return err
	}
	return os.WriteFile(serviceFile, []byte(serviceText(program)), 0o644)
}

func copyProgram(from, to string) error {
	in, err := os.Open(from)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.CreateTemp(filepath.Dir(to), ".orbit-helper-*")
	if err != nil {
		return err
	}
	defer os.Remove(out.Name())
	_, cerr := io.Copy(out, in)
	if err := errors.Join(cerr, out.Chmod(0o755), out.Sync(), out.Close()); err != nil {
		return err
	}
	return os.Rename(out.Name(), to)
}

func removeFiles(purge bool) error {
	dirs := helper.DefaultDirs()
	files := []string{serviceFile, dirs.Socket, dirs.Config, helper.Program()}
	files = append(files, extraFiles...)
	if purge {
		files = append(files, dirs.Log, dirs.Log+".1")
	}
	var errs []error
	for _, f := range files {
		if err := os.Remove(f); err != nil && !errors.Is(err, os.ErrNotExist) {
			errs = append(errs, err)
		}
	}
	_ = os.Remove(filepath.Dir(dirs.Config))
	_ = os.Remove(filepath.Dir(dirs.Socket))
	if purge {
		errs = append(errs, os.RemoveAll(dirs.State))
	}
	return errors.Join(errs...)
}

func run(name string, args ...string) error {
	_, err := host.Real{}.Run(context.Background(), name, args...)
	return err
}

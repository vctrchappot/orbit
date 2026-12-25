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
	"strings"
	"syscall"

	"golang.org/x/sys/windows"

	"github.com/vctr/compute-hub/services/agent/internal/helper"
	"github.com/vctr/compute-hub/services/agent/internal/host"
)

const (
	hangup   = syscall.SIGHUP
	taskName = "OrbitHelper"
)

func needAdmin() error {
	if !windows.GetCurrentProcessToken().IsElevated() {
		return errors.New("run this in a terminal that was started as administrator")
	}
	return nil
}

func ask(question string) bool {
	con, err := os.OpenFile("CONIN$", os.O_RDWR, 0)
	if err != nil {
		return false
	}
	defer con.Close()
	fmt.Printf("\n%s [y/N] ", question)
	line, _ := bufio.NewReader(con).ReadString('\n')
	return strings.EqualFold(strings.TrimSpace(line), "y") || strings.EqualFold(strings.TrimSpace(line), "yes")
}

// lookupAccount returns the SID, which stays the same when an account is renamed.
func lookupAccount(name string) (string, int, error) {
	u, err := user.Lookup(name)
	if err != nil {
		return "", 0, fmt.Errorf("--user: %w", err)
	}
	if u.Uid == "S-1-5-18" {
		return "", 0, errors.New("--user must be the ordinary account the agent runs as")
	}
	return u.Uid, 0, nil
}

func prepareState(d helper.Dirs) error {
	return errors.Join(helper.ProtectDir(filepath.Dir(d.State)), helper.ProtectDir(d.State))
}

func installFiles(cfg helper.Config) error {
	dirs := helper.DefaultDirs()
	program := helper.Program()
	if err := errors.Join(prepareState(dirs), helper.ProtectDir(filepath.Dir(program))); err != nil {
		return err
	}
	self, err := os.Executable()
	if err != nil {
		return err
	}
	if !strings.EqualFold(self, program) {
		in, err := os.Open(self)
		if err != nil {
			return err
		}
		defer in.Close()
		out, err := os.Create(program)
		if err != nil {
			return err
		}
		_, cerr := io.Copy(out, in)
		if err := errors.Join(cerr, out.Close()); err != nil {
			return err
		}
	}
	// The user's agent reaches only the socket directory below, not the policy.
	return helper.SaveConfig(host.Real{}, dirs.Config, cfg)
}

func powershell(script string) error {
	// Without the exit, a last command that quietly found nothing counts as a failure.
	// A real error has ended the script before.
	_, err := host.Real{}.Run(context.Background(), "powershell.exe", "-NoProfile", "-NonInteractive", "-Command", "$ErrorActionPreference='Stop'; "+script+"; exit 0")
	return err
}

func startService() error {
	return powershell(`$a=New-ScheduledTaskAction -Execute '` + helper.Program() + `' -Argument 'serve';` +
		`$t=New-ScheduledTaskTrigger -AtStartup;` +
		`$p=New-ScheduledTaskPrincipal -UserId 'S-1-5-18' -LogonType ServiceAccount -RunLevel Highest;` +
		`$s=New-ScheduledTaskSettingsSet -AllowStartIfOnBatteries -DontStopIfGoingOnBatteries -ExecutionTimeLimit ([TimeSpan]::Zero) -RestartCount 999 -RestartInterval (New-TimeSpan -Minutes 1);` +
		`Register-ScheduledTask -TaskName '` + taskName + `' -Action $a -Trigger $t -Principal $p -Settings $s -Force | Out-Null; Start-ScheduledTask -TaskName '` + taskName + `'`)
}

func stopService() error {
	return powershell(`$t=Get-ScheduledTask -TaskName '` + taskName + `' -ErrorAction SilentlyContinue; if ($t) { Stop-ScheduledTask -InputObject $t; Unregister-ScheduledTask -InputObject $t -Confirm:$false; Start-Sleep -Milliseconds 500 }`)
}

func removeFiles(purge bool) error {
	dirs := helper.DefaultDirs()
	var errs []error
	for _, f := range []string{dirs.Socket, dirs.Config, helper.Program()} {
		if err := os.Remove(f); err != nil && !errors.Is(err, os.ErrNotExist) {
			errs = append(errs, err)
		}
	}
	_ = os.Remove(filepath.Dir(helper.Program()))
	if purge {
		errs = append(errs, os.RemoveAll(filepath.Dir(dirs.State)))
	}
	return errors.Join(errs...)
}

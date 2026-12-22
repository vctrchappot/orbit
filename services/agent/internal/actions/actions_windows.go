//go:build windows

package actions

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Windows actions run inside the signed-in user's interactive session (the agent
// is a per-user Scheduled Task, not a SYSTEM service). Nothing here changes
// BitLocker, UAC, Defender or firewall settings.

var (
	user32                  = windows.NewLazySystemDLL("user32.dll")
	procLockWorkStation     = user32.NewProc("LockWorkStation")
	powrprof                = windows.NewLazySystemDLL("powrprof.dll")
	procSetSuspendState     = powrprof.NewProc("SetSuspendState")
	procCallNtPowerInfo     = powrprof.NewProc("CallNtPowerInformation")
	advapi32                = windows.NewLazySystemDLL("advapi32.dll")
	procAdjustTokenPrivs    = advapi32.NewProc("AdjustTokenPrivileges")
	sleepDispatchDelay      = 1500 * time.Millisecond
	systemPowerCapabilities = uintptr(4) // POWER_INFORMATION_LEVEL.SystemPowerCapabilities
	sizeofPowerCapabilities = 76         // sizeof(SYSTEM_POWER_CAPABILITIES)
	offsetSystemS3          = 5
	offsetAoAc              = 20
)

type powerCaps struct {
	s3, modernStandby, known bool
}

var hostPowerCaps = sync.OnceValue(func() powerCaps {
	buf := make([]byte, sizeofPowerCapabilities)
	r, _, _ := procCallNtPowerInfo.Call(systemPowerCapabilities, 0, 0, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	if r != 0 { // NTSTATUS != STATUS_SUCCESS
		return powerCaps{}
	}
	return powerCaps{s3: buf[offsetSystemS3] != 0, modernStandby: buf[offsetAoAc] != 0, known: true}
})

func platformSupportsLock() bool { return true }

// platformPowerActions only offers "sleep" when the firmware exposes S3. Modern
// Standby (S0ix) PCs cannot be put into S3 via the API, and Compute Hub will not
// substitute hibernate or "display off" and call it sleep.
func platformPowerActions() []string {
	list := []string{}
	if caps := hostPowerCaps(); caps.known && caps.s3 {
		list = append(list, "sleep")
	}
	return append(list, "restart", "shutdown")
}

func enableShutdownPrivilege() error {
	var token windows.Token
	if err := windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_ADJUST_PRIVILEGES|windows.TOKEN_QUERY, &token); err != nil {
		return fmt.Errorf("open process token: %w", err)
	}
	defer token.Close()
	name, err := windows.UTF16PtrFromString("SeShutdownPrivilege")
	if err != nil {
		return err
	}
	var luid windows.LUID
	if err := windows.LookupPrivilegeValue(nil, name, &luid); err != nil {
		return fmt.Errorf("lookup SeShutdownPrivilege: %w", err)
	}
	tp := windows.Tokenprivileges{PrivilegeCount: 1}
	tp.Privileges[0] = windows.LUIDAndAttributes{Luid: luid, Attributes: windows.SE_PRIVILEGE_ENABLED}
	// Called via LazyProc so the thread's last-error is captured atomically:
	// AdjustTokenPrivileges returns TRUE with ERROR_NOT_ALL_ASSIGNED when the
	// account does not hold the privilege at all.
	r, _, callErr := procAdjustTokenPrivs.Call(uintptr(token), 0, uintptr(unsafe.Pointer(&tp)), 0, 0, 0)
	if r == 0 {
		return fmt.Errorf("enable SeShutdownPrivilege: %w", callErr)
	}
	if errno, ok := callErr.(syscall.Errno); ok && errno == syscall.Errno(windows.ERROR_NOT_ALL_ASSIGNED) {
		return fmt.Errorf("this account does not hold SeShutdownPrivilege")
	}
	return nil
}

func shutdownExe() string {
	root := os.Getenv("SystemRoot")
	if root == "" {
		root = `C:\Windows`
	}
	return filepath.Join(root, "System32", "shutdown.exe")
}

func runHidden(ctx context.Context, exe string, args ...string) error {
	cmd := exec.CommandContext(ctx, exe, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_NO_WINDOW}
	out, err := cmd.CombinedOutput()
	if err != nil {
		if msg := strings.TrimSpace(string(out)); msg != "" {
			return fmt.Errorf("%w: %s", err, msg)
		}
		return err
	}
	return nil
}

func executePlatform(ctx context.Context, actionType string, onBeforeSleep func()) (status, msg string) {
	c, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	switch actionType {
	case "lock_screen":
		if r, _, err := procLockWorkStation.Call(); r == 0 {
			return "failed", "LockWorkStation failed (agent must run in the interactive user session): " + err.Error()
		}
		return "succeeded", "Workstation locked"

	case "sleep":
		if err := enableShutdownPrivilege(); err != nil {
			return "failed", "Cannot request sleep: " + err.Error()
		}
		if onBeforeSleep != nil {
			onBeforeSleep()
		}
		// Dispatch after the result has been sent: SetSuspendState blocks until
		// resume, by which point the WebSocket is gone.
		go func() {
			time.Sleep(sleepDispatchDelay)
			// bHibernate=FALSE, bForce=FALSE (apps may veto), bWakeupEventsDisabled=FALSE (keep WoL/timers armed).
			_, _, _ = procSetSuspendState.Call(0, 0, 0)
		}()
		return "succeeded", "S3 sleep requested; the system will suspend in ~2 seconds unless an application vetoes it"

	case "restart":
		if err := runHidden(c, shutdownExe(), "/r", "/t", "5", "/d", "p:0:0", "/c", "Restart requested via Compute Hub"); err != nil {
			return "failed", "shutdown.exe /r failed: " + err.Error()
		}
		return "succeeded", "Restart scheduled in 5 seconds (BitLocker PIN or sign-in may be required before the agent reconnects)"

	case "shutdown":
		// Full shutdown (no /hybrid): S5 is the state most NICs can be woken from by WoL.
		if err := runHidden(c, shutdownExe(), "/s", "/t", "5", "/d", "p:0:0", "/c", "Shutdown requested via Compute Hub"); err != nil {
			return "failed", "shutdown.exe /s failed: " + err.Error()
		}
		return "succeeded", "Full shutdown scheduled in 5 seconds"
	}
	return "unsupported", "Action is not in the agent allowlist"
}

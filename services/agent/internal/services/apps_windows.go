//go:build windows

package services

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"github.com/vctr/compute-hub/services/agent/internal/sysexec"
	"golang.org/x/sys/windows"
)

func samePath(a, b string) bool { return strings.EqualFold(filepath.Clean(a), filepath.Clean(b)) }

func isSelf(pid int) bool { return pid == os.Getpid() || pid == os.Getppid() || pid <= 4 }

var getProcessMemoryInfo = windows.NewLazySystemDLL("psapi.dll").NewProc("GetProcessMemoryInfo")

type processMemoryCounters struct {
	cb, pageFaultCount                                                   uint32
	peakWorkingSetSize, workingSetSize                                   uintptr
	quotaPeakPagedPool, quotaPagedPool, quotaPeakNonPaged, quotaNonPaged uintptr
	pagefileUsage, peakPagefileUsage                                     uintptr
}

// Processes lists running programs. Ones the agent may not open are reported as
// not its own, with their name only.
func Processes(context.Context) ([]Process, error) {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil, err
	}
	defer windows.CloseHandle(snap)
	self := currentUserSID()
	var entry windows.ProcessEntry32
	entry.Size = uint32(unsafe.Sizeof(entry))
	list := []Process{}
	for err = windows.Process32First(snap, &entry); err == nil; err = windows.Process32Next(snap, &entry) {
		p := Process{PID: int(entry.ProcessID), Name: windows.UTF16ToString(entry.ExeFile[:])}
		if h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, entry.ProcessID); err == nil {
			buf := make([]uint16, 1024)
			n := uint32(len(buf))
			if windows.QueryFullProcessImageName(h, 0, &buf[0], &n) == nil {
				p.path = windows.UTF16ToString(buf[:n])
			}
			var mem processMemoryCounters
			mem.cb = uint32(unsafe.Sizeof(mem))
			if ok, _, _ := getProcessMemoryInfo.Call(uintptr(h), uintptr(unsafe.Pointer(&mem)), uintptr(mem.cb)); ok != 0 {
				p.MemoryBytes = int64(mem.workingSetSize)
			}
			var token windows.Token
			if windows.OpenProcessToken(h, windows.TOKEN_QUERY, &token) == nil {
				if u, err := token.GetTokenUser(); err == nil {
					p.Own = self != "" && u.User.Sid.String() == self
				}
				token.Close()
			}
			windows.CloseHandle(h)
		}
		list = append(list, p)
	}
	return list, nil
}

func currentUserSID() string {
	u, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return ""
	}
	return u.User.Sid.String()
}

// fillArgs reads command lines, which is slow enough to do only when a
// registered entry has arguments to compare.
func fillArgs(ctx context.Context, procs []Process, apps []App) {
	if !slices.ContainsFunc(apps, func(a App) bool { return len(a.Args) > 0 }) {
		return
	}
	out, err := sysexec.Output(ctx, 20*time.Second, "powershell", "-NoProfile", "-NonInteractive", "-Command",
		`Get-CimInstance Win32_Process | ForEach-Object { "$($_.ProcessId) $($_.CommandLine)" }`)
	if err != nil {
		return
	}
	lines := parsePIDText(strings.ReplaceAll(out, "\r", ""))
	for i := range procs {
		if line := lines[procs[i].PID]; line != "" {
			procs[i].args = strings.Fields(line)
		}
	}
}

// terminate asks the program to close and forces it if it will not.
func terminate(ctx context.Context, pid int) error {
	id := strconv.Itoa(pid)
	if _, err := sysexec.Output(ctx, 10*time.Second, "taskkill", "/PID", id); err == nil {
		h, err := windows.OpenProcess(windows.SYNCHRONIZE, false, uint32(pid))
		if err != nil {
			return nil
		}
		defer windows.CloseHandle(h)
		if state, _ := windows.WaitForSingleObject(h, 8000); state == windows.WAIT_OBJECT_0 {
			return nil
		}
	}
	_, err := sysexec.Output(ctx, 10*time.Second, "taskkill", "/F", "/PID", id)
	return err
}

func launch(_ context.Context, a App) error {
	cmd := exec.Command(a.Path, a.Args...)
	cmd.Dir, _ = os.UserHomeDir()
	// Outlives the agent and its console.
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.DETACHED_PROCESS | windows.CREATE_NEW_PROCESS_GROUP}
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }()
	return nil
}

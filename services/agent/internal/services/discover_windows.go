package services

import (
	"context"
	"errors"
	"os"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/vctr/compute-hub/services/agent/internal/sysexec"
)

// systemUnitsNow asks the service manager and the kernel, with no more rights than
// any account has. PowerShell could tell the same but takes seconds each time.
func systemUnitsNow(ctx context.Context) ([]Unit, map[string][]Port, bool) {
	list, err := winServices()
	if err != nil {
		return nil, nil, false
	}
	root := os.Getenv("SystemRoot")
	programs := []string{os.Getenv("ProgramFiles"), os.Getenv("ProgramFiles(x86)"), os.Getenv("ProgramData")}
	units, mains := []Unit{}, map[int]string{}
	for _, s := range list {
		if u, ok := winUnit(s, root, programs); ok {
			units = append(units, u)
			if s.running && s.pid > 0 {
				mains[s.pid] = unitKey(u.ID, false)
			}
		}
	}
	units, ports := withProcs(units, mains, winProcs(), systemListeners(ctx))
	return units, ports, true
}

func systemListeners(ctx context.Context) []listener {
	out, _ := sysexec.Output(ctx, 6*time.Second, os.Getenv("SystemRoot")+`\System32\netstat.exe`, "-ano")
	return parseWindowsListeners(out)
}

// buffer calls read with a growing buffer until everything fits. It is made of
// 8-byte words, because the answers hold structures with pointers.
func buffer(size uint32, tooSmall error, read func(p unsafe.Pointer, size uint32, needed *uint32) error) ([]uint64, error) {
	for range 6 {
		buf, needed := make([]uint64, size/8+1), uint32(0)
		err := read(unsafe.Pointer(&buf[0]), uint32(len(buf)*8), &needed)
		if !errors.Is(err, tooSmall) {
			return buf, err
		}
		// It can grow between two calls.
		size = max(size, needed) + max(size, needed)/4
	}
	return nil, tooSmall
}

func winServices() ([]winService, error) {
	mgr, err := windows.OpenSCManager(nil, nil, windows.SC_MANAGER_CONNECT|windows.SC_MANAGER_ENUMERATE_SERVICE)
	if err != nil {
		return nil, err
	}
	defer windows.CloseServiceHandle(mgr)
	var count uint32
	// needed is what is left to read, on top of this buffer.
	buf, err := buffer(256<<10, windows.ERROR_MORE_DATA, func(p unsafe.Pointer, size uint32, needed *uint32) error {
		err := windows.EnumServicesStatusEx(mgr, windows.SC_ENUM_PROCESS_INFO, windows.SERVICE_WIN32, windows.SERVICE_STATE_ALL, (*byte)(p), size, needed, &count, nil, nil)
		*needed += size
		return err
	})
	if err != nil {
		return nil, err
	}
	list := []winService{}
	if count == 0 {
		return list, nil
	}
	for _, e := range unsafe.Slice((*windows.ENUM_SERVICE_STATUS_PROCESS)(unsafe.Pointer(&buf[0])), count) {
		st := e.ServiceStatusProcess
		s := winService{
			name: windows.UTF16PtrToString(e.ServiceName), display: windows.UTF16PtrToString(e.DisplayName),
			running: st.CurrentState == windows.SERVICE_RUNNING || st.CurrentState == windows.SERVICE_START_PENDING,
			pid:     int(st.ProcessId), exitCode: st.Win32ExitCode,
		}
		s.command, s.automatic = winConfig(mgr, e.ServiceName)
		list = append(list, s)
	}
	return list, nil
}

// winConfig is empty for a service that hides its settings from normal accounts.
func winConfig(mgr windows.Handle, name *uint16) (command string, automatic bool) {
	h, err := windows.OpenService(mgr, name, windows.SERVICE_QUERY_CONFIG)
	if err != nil {
		return "", false
	}
	defer windows.CloseServiceHandle(h)
	buf, err := buffer(2<<10, windows.ERROR_INSUFFICIENT_BUFFER, func(p unsafe.Pointer, size uint32, needed *uint32) error {
		return windows.QueryServiceConfig(h, (*windows.QUERY_SERVICE_CONFIG)(p), size, needed)
	})
	if err != nil {
		return "", false
	}
	c := (*windows.QUERY_SERVICE_CONFIG)(unsafe.Pointer(&buf[0]))
	return windows.UTF16PtrToString(c.BinaryPathName), c.StartType == windows.SERVICE_AUTO_START
}

func winProcs() map[int]proc {
	procs := map[int]proc{}
	buf, err := buffer(512<<10, windows.STATUS_INFO_LENGTH_MISMATCH, func(p unsafe.Pointer, size uint32, needed *uint32) error {
		return windows.NtQuerySystemInformation(windows.SystemProcessInformation, p, size, needed)
	})
	if err != nil {
		return procs
	}
	end := uintptr(len(buf) * 8)
	for at := uintptr(0); at+unsafe.Sizeof(windows.SYSTEM_PROCESS_INFORMATION{}) <= end; {
		p := (*windows.SYSTEM_PROCESS_INFORMATION)(unsafe.Add(unsafe.Pointer(&buf[0]), at))
		created := windows.Filetime{LowDateTime: uint32(p.CreateTime), HighDateTime: uint32(p.CreateTime >> 32)}
		procs[int(p.UniqueProcessID)] = proc{parent: int(p.InheritedFromUniqueProcessID), memory: int64(p.WorkingSetSize), since: time.Unix(0, created.Nanoseconds())}
		if p.NextEntryOffset == 0 {
			break
		}
		at += uintptr(p.NextEntryOffset)
	}
	return procs
}

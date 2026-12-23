package ci

import (
	"runtime"

	"golang.org/x/sys/windows"
)

var setThreadExecutionState = windows.NewLazySystemDLL("kernel32.dll").NewProc("SetThreadExecutionState")

// keepAwake stops idle sleep while a job runs. The state belongs to a thread,
// so one is held until release.
func keepAwake() func() {
	const continuous, systemRequired = 0x80000000, 0x00000001
	done := make(chan struct{})
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		_, _, _ = setThreadExecutionState.Call(continuous | systemRequired)
		<-done
		_, _, _ = setThreadExecutionState.Call(continuous)
	}()
	return func() { close(done) }
}

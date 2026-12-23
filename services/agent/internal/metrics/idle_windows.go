//go:build windows

package metrics

import (
	"context"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	getLastInputInfo = windows.NewLazySystemDLL("user32.dll").NewProc("GetLastInputInfo")
	getTickCount     = windows.NewLazySystemDLL("kernel32.dll").NewProc("GetTickCount")
)

// userIdle is the time since the last keyboard or mouse input in this session.
func userIdle(context.Context) *int64 {
	info := struct{ size, tick uint32 }{size: 8}
	if ok, _, _ := getLastInputInfo.Call(uintptr(unsafe.Pointer(&info))); ok == 0 {
		return nil
	}
	now, _, _ := getTickCount.Call()
	s := int64(uint32(now)-info.tick) / 1000
	return &s
}

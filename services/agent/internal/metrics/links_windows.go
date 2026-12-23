//go:build windows

package metrics

import (
	"context"
	"time"
	"unsafe"

	"github.com/vctr/compute-hub/services/agent/internal/sysexec"
	"golang.org/x/sys/windows"
)

func platformLinks(ctx context.Context) map[string]linkInfo {
	out := map[string]linkInfo{}
	size := uint32(16 << 10)
	var buf []byte
	for range 3 {
		buf = make([]byte, size)
		err := windows.GetAdaptersAddresses(windows.AF_UNSPEC, windows.GAA_FLAG_INCLUDE_ALL_INTERFACES, 0,
			(*windows.IpAdapterAddresses)(unsafe.Pointer(&buf[0])), &size)
		if err == nil {
			break
		}
		if err != windows.ERROR_BUFFER_OVERFLOW {
			return out
		}
		buf = nil
	}
	if buf == nil {
		return out
	}
	armed, _ := sysexec.Output(ctx, 5*time.Second, "powercfg", "/devicequery", "wake_armed")
	for a := (*windows.IpAdapterAddresses)(unsafe.Pointer(&buf[0])); a != nil; a = a.Next {
		var li linkInfo
		switch a.IfType {
		case windows.IF_TYPE_ETHERNET_CSMACD:
			li.kind = KindEthernet
		case windows.IF_TYPE_IEEE80211:
			li.kind = KindWiFi
		default:
			li.kind = KindVirtual
		}
		description := windows.UTF16PtrToString(a.Description)
		if classify(description, "", nil) == KindVirtual {
			li.kind = KindVirtual
		}
		if li.kind != KindVirtual {
			li.wake = wakeArmed(armed, description)
		}
		out[windows.UTF16PtrToString(a.FriendlyName)] = li
	}
	return out
}

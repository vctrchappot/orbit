//go:build darwin

package identity

import (
	"context"
	"regexp"
	"time"

	"github.com/vctr/compute-hub/services/agent/internal/sysexec"
)

var uuidRe = regexp.MustCompile(`"IOPlatformUUID"\s*=\s*"([^"]+)"`)

func rawID(ctx context.Context) string {
	out, err := sysexec.Output(ctx, 3*time.Second, "ioreg", "-rd1", "-c", "IOPlatformExpertDevice")
	if m := uuidRe.FindStringSubmatch(out); err == nil && m != nil {
		return m[1]
	}
	return ""
}

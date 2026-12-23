//go:build darwin

package metrics

import (
	"context"
	"regexp"
	"strconv"
	"time"

	"github.com/vctr/compute-hub/services/agent/internal/sysexec"
)

var hidIdleRe = regexp.MustCompile(`"HIDIdleTime"\s*=\s*(\d+)`)

// userIdle is the time since the last keyboard or mouse input.
func userIdle(ctx context.Context) *int64 {
	out, err := sysexec.Output(ctx, 5*time.Second, "ioreg", "-c", "IOHIDSystem", "-d", "4")
	if err != nil {
		return nil
	}
	m := hidIdleRe.FindStringSubmatch(out)
	if m == nil {
		return nil
	}
	ns, err := strconv.ParseInt(m[1], 10, 64)
	if err != nil {
		return nil
	}
	s := ns / int64(time.Second)
	return &s
}

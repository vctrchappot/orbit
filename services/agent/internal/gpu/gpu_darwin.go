//go:build darwin

package gpu

import (
	"context"
	"time"

	"github.com/vctr/compute-hub/services/agent/internal/sysexec"
)

const platformSupported = true

func collectPlatform(ctx context.Context) []GPU {
	out, err := sysexec.Output(ctx, 3*time.Second, "ioreg", "-r", "-d", "1", "-w", "0", "-c", "IOAccelerator")
	if err != nil {
		return nil
	}
	return Merge(ParseIORegAccelerators(out), nil)
}

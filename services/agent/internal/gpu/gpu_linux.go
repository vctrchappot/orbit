//go:build linux

package gpu

import (
	"context"
	"time"

	"github.com/vctr/compute-hub/services/agent/internal/sysexec"
)

const platformSupported = true

func collectPlatform(ctx context.Context) []GPU {
	var detailed []GPU
	if smi, ok := sysexec.FindExe("nvidia-smi"); ok {
		if out, err := sysexec.Output(ctx, 4*time.Second, smi, NvidiaQueryArgs...); err == nil {
			detailed = ParseNvidiaSMI(out)
		}
	}
	return Merge(detailed, ReadDRMSysfs("/sys/class/drm"))
}

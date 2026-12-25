package pause

import (
	"context"
	"time"

	"github.com/vctr/compute-hub/services/agent/internal/sysexec"
)

const systemSignals = false

func systemCause(context.Context, time.Time) (cause, by string) { return "", "" }

func systemEnded(ctx context.Context, from, to time.Time) (ending, bool) {
	out, err := sysexec.Output(ctx, 15*time.Second, "wevtutil", "qe", "System", "/rd:true", "/c:20", "/f:xml",
		"/q:*[System[(EventID=1074 or EventID=41)]]")
	if err != nil {
		return ending{}, false
	}
	return parseWindowsEvents(out, from, to)
}

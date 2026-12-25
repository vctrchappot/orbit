package pause

import (
	"context"
	"time"

	"github.com/vctr/compute-hub/services/agent/internal/sysexec"
)

const systemSignals = true

// systemEnded never says whether the end was clean: the agent's own note does.
// It only looks for the cause, which needs an account that may read the journal.
func systemEnded(context.Context, time.Time, time.Time) (ending, bool) { return ending{}, false }

func systemCause(ctx context.Context, end time.Time) (cause, by string) {
	out, err := sysexec.Output(ctx, 10*time.Second, "journalctl", "-b", "-1", "-q", "--no-pager", "-o", "short-unix", "-n", "30",
		"-g", "COMMAND=|key pressed|unattended-upgrade")
	if err != nil {
		return "", ""
	}
	return parseJournal(out, end)
}

//go:build !linux && !windows

package pause

import (
	"context"
	"time"
)

const systemSignals = true

func systemEnded(context.Context, time.Time, time.Time) (ending, bool) { return ending{}, false }

func systemCause(context.Context, time.Time) (cause, by string) { return "", "" }

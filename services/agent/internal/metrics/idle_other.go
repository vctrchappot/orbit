//go:build !darwin && !windows

package metrics

import "context"

// userIdle is unknown here: Linux has no desktop-independent idle time.
func userIdle(context.Context) *int64 { return nil }

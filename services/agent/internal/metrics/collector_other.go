//go:build !darwin && !linux && !windows

package metrics

import "context"

// collectPlatform reports only portable fields (hostname, cores, NICs) on platforms
// without a native collector. Nothing is fabricated.
func collectPlatform(_ context.Context, _ *Snapshot) {}

func platformMetrics() []string { return []string{"network"} }

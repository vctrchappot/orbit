//go:build !darwin && !linux && !windows

package gpu

import "context"

const platformSupported = false

func collectPlatform(context.Context) []GPU { return nil }

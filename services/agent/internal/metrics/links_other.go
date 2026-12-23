//go:build !darwin && !linux && !windows

package metrics

import "context"

func platformLinks(context.Context) map[string]linkInfo { return nil }

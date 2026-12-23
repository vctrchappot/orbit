//go:build !darwin && !linux && !windows

package ci

func keepAwake() func() { return func() {} }

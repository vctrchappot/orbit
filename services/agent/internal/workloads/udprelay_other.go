//go:build !linux

package workloads

import "errors"

// Workloads run on Linux only.
func bindToInterface(uintptr, string) error { return errors.New("UDP ports need Linux") }

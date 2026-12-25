//go:build windows

package workloads

import "errors"

func freeSpace(string) (int64, error) { return 0, errors.New("workloads run on Linux only") }

//go:build !linux && !darwin && !windows

package helper

import (
	"errors"
	"net"
)

func peerUID(*net.UnixConn) (int, error) { return 0, errors.New("not supported on this system") }

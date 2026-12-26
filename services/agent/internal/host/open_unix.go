//go:build !windows

package host

import (
	"os"
	"syscall"
)

// openNow does not wait for the other end of a pipe.
func openNow(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
}

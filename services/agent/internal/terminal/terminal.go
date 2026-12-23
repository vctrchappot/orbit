// Package terminal runs the user's login shell on a pseudo terminal. It is only
// reachable when the device owner opted in with --allow-terminal.
package terminal

import "io"

// Session is one running shell.
type Session interface {
	io.ReadWriteCloser
	Resize(cols, rows int) error
	// Wait blocks until the shell exits and returns its exit code.
	Wait() int
}

func clamp(v, def int) int {
	if v < 2 || v > 1000 {
		return def
	}
	return v
}

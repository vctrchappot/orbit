// Package logbuf keeps the agent's recent log lines so they can be read from the
// dashboard without access to the machine.
package logbuf

import (
	"bytes"
	"io"
	"sync"
)

const keep = 300

var (
	mu    sync.Mutex
	lines []string
)

type writer struct{ out io.Writer }

// Tee writes to out and remembers each line.
func Tee(out io.Writer) io.Writer { return writer{out} }

func (w writer) Write(p []byte) (int, error) {
	mu.Lock()
	for _, l := range bytes.Split(bytes.TrimRight(p, "\n"), []byte("\n")) {
		if len(l) > 2000 {
			l = l[:2000]
		}
		lines = append(lines, string(l))
	}
	if len(lines) > keep {
		lines = append([]string(nil), lines[len(lines)-keep:]...)
	}
	mu.Unlock()
	// A broken log file must not lose the in-memory copy or stop the agent.
	_, _ = w.out.Write(p)
	return len(p), nil
}

// Lines returns the remembered lines, oldest first.
func Lines() []string {
	mu.Lock()
	defer mu.Unlock()
	return append([]string{}, lines...)
}

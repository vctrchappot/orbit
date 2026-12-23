package terminal

import (
	"runtime"
	"strings"
	"testing"
	"time"
)

// Runs a real shell on a real pseudo terminal on every CI platform.
func TestShellRoundTrip(t *testing.T) {
	s, err := Start(80, 24)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	out := make(chan string, 1)
	go func() {
		var all strings.Builder
		buf := make([]byte, 4096)
		for {
			n, err := s.Read(buf)
			all.Write(buf[:n])
			if strings.Contains(all.String(), "orbit-42") || err != nil {
				out <- all.String()
				return
			}
		}
	}()
	// The expression must be evaluated, so the typed line alone cannot match.
	cmd := "echo orbit-$((40+2))\r"
	if runtime.GOOS == "windows" {
		cmd = "echo \"orbit-$(40+2)\"\r"
	}
	time.Sleep(2 * time.Second)
	if _, err := s.Write([]byte(cmd)); err != nil {
		t.Fatal(err)
	}
	if err := s.Resize(120, 40); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-out:
		if !strings.Contains(got, "orbit-42") {
			t.Fatalf("no result in %q", got)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("shell did not answer")
	}
}

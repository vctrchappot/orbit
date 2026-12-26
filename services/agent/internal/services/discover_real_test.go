//go:build darwin || windows

package services

import (
	"context"
	"net"
	"os"
	"runtime"
	"slices"
	"testing"
)

// The real system of the machine that runs the tests, only read.
func TestSystemUnitsOfThisMachine(t *testing.T) {
	units, ports, ok := systemUnitsNow(context.Background())
	if !ok {
		t.Fatal("the system did not answer")
	}
	for _, u := range joinUnits(units, ports, nil, nil) {
		t.Logf("%+v", u)
		if u.ID == "" || u.Name == "" || (runtime.GOOS == "windows" && u.State == StatusRunning && (u.MemoryBytes == 0 || u.Since == "")) {
			t.Errorf("incomplete: %+v", u)
		}
	}
}

func TestListenersOfThisMachine(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	want := listener{pid: os.Getpid(), port: l.Addr().(*net.TCPAddr).Port, local: true}
	if got := systemListeners(context.Background()); !slices.Contains(got, want) {
		t.Errorf("%+v is missing in %+v", want, got)
	}
}

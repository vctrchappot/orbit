//go:build !windows

package helper

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestSocketAnswersItsUserOnly(t *testing.T) {
	// Socket paths are limited to about 100 bytes.
	dir, err := os.MkdirTemp("/tmp", "orbit")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "run", "h.sock")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if _, err := Call(ctx, path, Request{Op: "status"}); !errors.Is(err, ErrNotInstalled) {
		t.Fatal(err)
	}
	r := newRig(t, func(c *Config) { c.UID = os.Getuid() })
	quiet := slog.New(slog.NewTextHandler(io.Discard, nil))
	ln, err := Listen(path, r.config)
	if err != nil {
		t.Fatal(err)
	}
	if st, _ := os.Stat(path); st.Mode().Perm() != 0o600 {
		t.Fatalf("socket mode %v", st.Mode())
	}
	go Serve(ctx, ln, r.e, r.config, quiet)
	res, err := Call(ctx, path, Request{Op: "status"})
	if err != nil || !res.OK || res.Status.SSH == nil {
		t.Fatal(res, err)
	}
	env, _ := Seal(r.key, r.command(ActionPlan, sshOff()))
	if res, err = Call(ctx, path, Request{Op: "command", Envelope: &env}); err != nil || !res.OK {
		t.Fatal(res, err)
	}
	if res, _ = Call(ctx, path, Request{Op: "shell"}); res.OK {
		t.Fatal("unknown request accepted")
	}
	cancel()
	time.Sleep(50 * time.Millisecond)

	if os.Getuid() == 0 {
		return // root may always ask
	}
	other := r.config
	other.UID = os.Getuid() + 1
	ln, err = Listen(path, r.config)
	if err != nil {
		t.Fatal(err)
	}
	ctx2, cancel2 := context.WithCancel(context.Background())
	defer cancel2()
	go Serve(ctx2, ln, r.e, other, quiet)
	if res, err := Call(ctx2, path, Request{Op: "status"}); err == nil {
		t.Fatal("another user got an answer", res)
	}
}

package client

import (
	"context"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vctr/compute-hub/services/agent/internal/actions"
	"github.com/vctr/compute-hub/services/agent/internal/config"
	"github.com/vctr/compute-hub/services/agent/internal/update"
)

func TestCrashingUpdateIsRolledBackAndReported(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "compute-hub-agent")
	state := filepath.Join(dir, "update.json")
	for path, content := range map[string]string{exe: "new", exe + ".old": "old"} {
		if err := os.WriteFile(path, []byte(content), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	// This is the fourth start of the new version without ever connecting.
	if err := update.Save(state, update.Pending{ActionID: "act_1", From: "0.4.9", To: AgentVersion, Files: []string{exe}, Attempts: maxAttempts}); err != nil {
		t.Fatal(err)
	}
	r := NewRunner(config.Config{}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	r.EnableSelfUpdate(exe, state)
	ctx, cancel := context.WithCancel(context.Background())
	r.upd.stop = cancel
	r.resumeUpdate()

	if got, _ := os.ReadFile(exe); string(got) != "old" || !r.restartRequested() || ctx.Err() == nil {
		t.Fatalf("expected rollback and restart, binary=%q", got)
	}

	// The restored binary starts fresh and reports once it is connected.
	next := NewRunner(config.Config{}, r.logger)
	next.EnableSelfUpdate(exe, state)
	var sent actions.Result
	next.reportUpdate(func(res actions.Result) error { sent = res; return nil })
	if sent.Status != "failed" || sent.ActionID != "act_1" || !strings.Contains(sent.Message, "rolled back") {
		t.Fatalf("report: %+v", sent)
	}
	if update.Load(state) != nil {
		t.Fatal("update state must be cleared after reporting")
	}
}

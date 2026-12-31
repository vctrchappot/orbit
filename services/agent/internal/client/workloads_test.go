package client

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/vctr/compute-hub/services/agent/internal/config"
)

// The workload agent must not do anything else, even with every permission in its config.
func TestWorkloadAgentKnowsNothingElse(t *testing.T) {
	got := make(chan envelope, 50)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/agent/workloads/ws" {
			t.Errorf("called %s", r.URL.Path)
			http.Error(w, "", http.StatusNotFound)
			return
		}
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		for _, m := range []string{
			`{"type":"stream_open","id":"s1","payload":{"kind":"terminal"}}`,
			`{"type":"file_request","id":"f1","payload":{"op":"list"}}`,
			`{"type":"action_request","id":"a1","payload":{"action_id":"a1","action_type":"refresh_metrics"}}`,
			`{"type":"ci_run","payload":{"name":"x"}}`,
			`{"type":"info_request","id":"i1","payload":{"kind":"processes"}}`,
			`{"type":"info_request","id":"i2","payload":{"kind":"ssh_keys","params":{"grants":[]}}}`,
			`{"type":"info_request","id":"i3","payload":{"kind":"workload_logs","params":{"id":"wl_unknown0","container":"x"}}}`,
			`{"type":"ping","id":"p1"}`,
		} {
			_ = conn.Write(r.Context(), websocket.MessageText, []byte(m))
		}
		for {
			_, data, err := conn.Read(r.Context())
			if err != nil {
				return
			}
			var env envelope
			_ = json.Unmarshal(data, &env)
			got <- env
		}
	}))
	defer srv.Close()
	dir := t.TempDir()
	cfg := config.Config{ServerURL: srv.URL, DeviceID: "dev_1", AgentToken: "x", WorkloadAgent: true,
		AllowTerminal: true, AllowTunnels: true, AllowUnlock: true, AllowSSHKeys: true, AllowCI: true, AllowPowerActions: true, FileRoots: []string{dir}}
	r := NewWorkloadRunner(cfg, slog.New(slog.NewTextHandler(io.Discard, nil)), dir, filepath.Join(dir, "w.json"))
	if r.cfg.AllowTerminal || r.cfg.AllowTunnels || r.cfg.AllowUnlock || r.cfg.AllowSSHKeys || r.cfg.AllowCI || r.cfg.AllowPowerActions || len(r.cfg.FileRoots) > 0 {
		t.Fatalf("%+v", r.cfg)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { _ = r.Run(ctx); close(done) }()
	defer func() { cancel(); <-done }()
	pong, refused := false, map[string]bool{}
	for deadline := time.After(10 * time.Second); !pong || len(refused) < 3; {
		select {
		case env := <-got:
			switch env.Type {
			case "pong":
				pong = true
			case "workloads_state":
			case "info_response":
				var p map[string]any
				_ = json.Unmarshal(env.Payload, &p)
				if p["error"] == nil {
					t.Fatalf("%s was answered: %v", env.ID, p)
				}
				refused[env.ID] = true
			default:
				t.Fatalf("the workload agent sent %q", env.Type)
			}
		case <-deadline:
			t.Fatal("no answer", pong, refused)
		}
	}
}

func TestOpeningPortsNeedsThePermission(t *testing.T) {
	for _, allowed := range []bool{false, true} {
		opened := false
		r := NewRunner(config.Config{AllowWorkloads: allowed}, slog.New(slog.NewTextHandler(io.Discard, nil)))
		r.tailnet.Run = func(_ context.Context, _ time.Duration, _ string, args ...string) (string, error) {
			opened = opened || slices.Contains(args, "--bg")
			if args[0] == "status" {
				return `{"BackendState":"Running"}`, nil
			}
			return "{}", nil
		}
		res := r.openPorts(context.Background(), json.RawMessage(`{"ports":[{"port":25565,"host":21000}]}`))
		if opened != allowed || (res.Error == "") != allowed {
			t.Errorf("allowed=%v: opened=%v %v", allowed, opened, res)
		}
	}
}

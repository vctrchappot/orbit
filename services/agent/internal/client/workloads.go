package client

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"time"

	"github.com/coder/websocket"
	"github.com/vctr/compute-hub/services/agent/internal/actions"
	"github.com/vctr/compute-hub/services/agent/internal/config"
	"github.com/vctr/compute-hub/services/agent/internal/workloads"
)

// NewWorkloadRunner is the agent of the workload account. It reuses the
// connection and the signed self-update of the ordinary agent and none of its
// abilities: no terminal, files, power, tunnels, keys or CI jobs.
func NewWorkloadRunner(cfg config.Config, logger *slog.Logger, home, statePath string) *Runner {
	r := NewRunner(config.Config{ServerURL: cfg.ServerURL, DeviceID: cfg.DeviceID, DeviceName: cfg.DeviceName, AgentToken: cfg.AgentToken,
		AllowSelfUpdate: cfg.AllowSelfUpdate, UpdatePublicKey: cfg.UpdatePublicKey, WorkloadAgent: true}, logger)
	r.workloads = workloads.NewManager(home, statePath, AgentVersion, logger)
	r.workloads.SetCarrier(newCarrier(cfg))
	return r
}

// runWorkloads is one connection of the workload agent. These are all the
// messages it knows.
func (r *Runner) runWorkloads(ctx context.Context) error {
	conn, send, err := r.dial(ctx, "/api/v1/agent/workloads/ws")
	if err != nil {
		return err
	}
	defer conn.Close(websocket.StatusNormalClosure, "shutdown")
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go keepalive(ctx, conn, cancel)
	r.logger.Info("connected to control plane as the workload account", "server", r.cfg.ServerURL, "device_id", r.cfg.DeviceID)

	logUpdate := func(res actions.Result) error {
		r.logger.Info("agent update", "status", res.Status, "message", res.Message)
		return nil
	}
	r.reportUpdate(logUpdate) // being connected proves that a new version works
	r.workloads.SetSender(func(rep workloads.Report) error {
		raw, err := json.Marshal(rep)
		if err != nil {
			return err
		}
		return send(ctx, envelope{Type: "workloads_state", Timestamp: time.Now().UTC(), Payload: raw})
	})
	defer r.workloads.SetSender(nil)

	for {
		_, data, err := conn.Read(ctx)
		if err != nil {
			return err
		}
		var env envelope
		if json.Unmarshal(data, &env) != nil {
			continue
		}
		switch env.Type {
		case "revoked":
			return ErrRevoked
		case "ping":
			_ = send(ctx, envelope{Type: "pong", ID: env.ID, Timestamp: time.Now().UTC()})
		case "workloads":
			var p struct {
				Workloads []workloads.Workload `json:"workloads"`
			}
			if err := json.Unmarshal(env.Payload, &p); err != nil {
				r.logger.Warn("the list of workloads is malformed", "error", err)
				continue
			}
			if err := r.workloads.Set(p.Workloads); err != nil {
				r.logger.Error("the list of workloads could not be saved", "error", err)
			}
		case "update":
			r.startUpdate(ctx, "", r.capabilities(), logUpdate, func(string) {})
		case "info_request":
			go func() {
				raw, _ := json.Marshal(r.workloadInfo(ctx, env.Payload))
				_ = send(ctx, envelope{Type: "info_response", ID: env.ID, Timestamp: time.Now().UTC(), Payload: raw})
			}()
		}
	}
}

func (r *Runner) workloadInfo(ctx context.Context, payload json.RawMessage) any {
	var req struct {
		Kind   string `json:"kind"`
		Params struct {
			ID        string            `json:"id"`
			Container string            `json:"container"`
			Image     string            `json:"image"`
			Secrets   map[string]string `json:"secrets"`
			Action    string            `json:"action"`
			Backup    string            `json:"backup"`
			Host      string            `json:"host"`
			Username  string            `json:"username"`
			Password  string            `json:"password"`
			After     string            `json:"after"`
			Transfer  string            `json:"transfer"`
			Key       []byte            `json:"key"`
			Bytes     int64             `json:"bytes"`
			Size      int64             `json:"size"`
		} `json:"params"`
	}
	if json.Unmarshal(payload, &req) != nil {
		return map[string]any{"error": "unknown request"}
	}
	var out any
	var err error
	switch req.Kind {
	case "workload_logs":
		out, err = r.workloads.Logs(ctx, req.Params.ID, req.Params.Container, req.Params.After)
	case "workload_secrets":
		err = r.workloads.Secrets(ctx, req.Params.ID, req.Params.Secrets)
		out = map[string]any{}
	case "workload_backups":
		var list []workloads.Backup
		list, err = r.workloads.Backups(req.Params.ID)
		out = map[string]any{"backups": list}
	case "workload_backup":
		err = r.workloads.Do(ctx, req.Params.ID, req.Params.Action, req.Params.Backup)
		out = map[string]any{}
	case "image_info":
		out, err = r.workloads.Image(ctx, req.Params.Image)
	case "registry_save":
		err = r.workloads.SaveRegistry(ctx, req.Params.Host, req.Params.Username, req.Params.Password)
		out = map[string]any{}
	case "registry_delete":
		err = r.workloads.DeleteRegistry(req.Params.Host)
		out = map[string]any{}
	case "copy_expect":
		var key []byte
		key, err = r.workloads.ExpectCopy(req.Params.ID, req.Params.Transfer, req.Params.Bytes, req.Params.Size)
		out = map[string]any{"key": key}
	case "copy_send":
		err = r.workloads.SendCopy(req.Params.ID, req.Params.Backup, req.Params.Transfer, req.Params.Key)
		out = map[string]any{}
	case "copy_take":
		err = r.workloads.TakeCopy(req.Params.ID, req.Params.Transfer)
		out = map[string]any{}
	case "copy_drop":
		err = r.workloads.DropCopy(req.Params.ID)
		out = map[string]any{}
	default:
		err = errors.New("unknown request")
	}
	if err != nil {
		return map[string]any{"error": err.Error()}
	}
	return out
}

// openPorts is the management agent's part: this account runs Tailscale's
// "serve", the workload account cannot. Closing always works, opening needs the
// owner's permission.
func (r *Runner) openPorts(ctx context.Context, params json.RawMessage) workloads.OpenPorts {
	var req struct {
		Ports []workloads.Access `json:"ports"`
	}
	if json.Unmarshal(params, &req) != nil || len(req.Ports) > 100 {
		return workloads.OpenPorts{Error: "the port list is malformed"}
	}
	var refused error
	if len(req.Ports) > 0 && !r.cfg.AllowWorkloads {
		req.Ports, refused = nil, errors.New("workloads are turned off on this device; allow them there with: compute-hub-agent configure --allow-workloads, then restart the agent")
	}
	r.portsMu.Lock()
	defer r.portsMu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	out, err := r.tailnet.Sync(ctx, req.Ports)
	if refused != nil {
		err = refused
	}
	if err != nil {
		out.Error = err.Error()
	}
	return out
}

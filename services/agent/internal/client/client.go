package client

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"math/rand/v2"
	"net/http"
	"net/netip"
	"net/url"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/vctr/compute-hub/services/agent/internal/actions"
	"github.com/vctr/compute-hub/services/agent/internal/ci"
	"github.com/vctr/compute-hub/services/agent/internal/config"
	"github.com/vctr/compute-hub/services/agent/internal/files"
	"github.com/vctr/compute-hub/services/agent/internal/gpu"
	"github.com/vctr/compute-hub/services/agent/internal/identity"
	"github.com/vctr/compute-hub/services/agent/internal/logbuf"
	"github.com/vctr/compute-hub/services/agent/internal/metrics"
	"github.com/vctr/compute-hub/services/agent/internal/pause"
	"github.com/vctr/compute-hub/services/agent/internal/posture"
	"github.com/vctr/compute-hub/services/agent/internal/power"
	"github.com/vctr/compute-hub/services/agent/internal/services"
	"github.com/vctr/compute-hub/services/agent/internal/update"
	"github.com/vctr/compute-hub/services/agent/internal/wake"
	"github.com/vctr/compute-hub/services/agent/internal/workloads"
)

// AgentVersion is a variable only so release tests can stamp another number
// with -ldflags "-X .../client.AgentVersion=x.y.z".
var AgentVersion = "0.19.0"

var ErrRevoked = errors.New("agent credentials revoked by control plane")

type EnrollResult struct {
	DeviceID                 string `json:"device_id"`
	DeviceName               string `json:"device_name"`
	AgentToken               string `json:"agent_token"`
	HeartbeatIntervalSeconds int    `json:"heartbeat_interval_seconds"`
}

// BuildCapabilities is the agent-side allowlist advertised to the control plane.
// Service lifecycle actions appear only with the local --allow-service-control opt-in,
// and file browsing appears only when --file-roots is configured.
func BuildCapabilities(allow actions.Allow, allowService bool, browser *files.Browser) metrics.Capabilities {
	acts := actions.SupportedActions(allow)
	if allowService {
		acts = append(acts, services.ActionTypes...)
	}
	fams := metrics.PlatformMetrics()
	if gpu.Supported() {
		fams = append(fams, "gpu")
	}
	fams = append(fams, "services")
	var fileRoots []metrics.FileRootCapability
	if browser != nil {
		for _, r := range browser.Roots() {
			fileRoots = append(fileRoots, metrics.FileRootCapability{
				ID:       r.ID,
				Label:    r.Label,
				ReadOnly: r.ReadOnly,
			})
		}
	}
	return metrics.Capabilities{
		Actions:               acts,
		PowerActionsEnabled:   allow.Power,
		ServiceControlEnabled: allowService,
		FileRoots:             fileRoots,
		FileWriteEnabled:      browser != nil && browser.AllowWrite(),
		Metrics:               fams,
		WakeRelay:             true,
		FileStream:            browser != nil && len(fileRoots) > 0,
	}
}

// Heartbeat is the wire payload: the base snapshot plus GPU and service state.
type Heartbeat struct {
	metrics.Snapshot
	MachineID string             `json:"machine_id,omitempty"`
	GPUs      []gpu.GPU          `json:"gpus"`
	Power     power.Reading      `json:"power"`
	Services  []services.Service `json:"services"`
}

// meter keeps the energy counters between heartbeats.
var meter power.Meter

// CollectHeartbeat gathers a full heartbeat. Service probes are cached for 30s
// unless forceServices is set (after an action or an explicit refresh).
func CollectHeartbeat(ctx context.Context, caps metrics.Capabilities, prober *services.Prober, forceServices bool) Heartbeat {
	hb := Heartbeat{Snapshot: metrics.Collect(ctx, AgentVersion, caps), MachineID: identity.MachineID(ctx), GPUs: gpu.Collect(ctx), Power: meter.Read(ctx)}
	if prober != nil {
		hb.Services = prober.Snapshot(ctx, forceServices)
	}
	return hb
}

func Enroll(ctx context.Context, serverURL, token, deviceName string, allowPower, allowService bool, fileRoots []string, allowFileWrite bool) (EnrollResult, error) {
	browser := files.NewBrowser(fileRoots, allowFileWrite)
	caps := BuildCapabilities(actions.Allow{Power: allowPower}, allowService, browser)
	snap := metrics.Collect(ctx, AgentVersion, caps)

	// The Wake-on-LAN target must be the NIC the LAN actually sees, not merely the
	// first MAC in sort order (which is often a Hyper-V, Docker or randomized one).
	mac := snap.WakeMAC
	payload := map[string]any{
		"token":         strings.TrimSpace(token),
		"device_name":   strings.TrimSpace(deviceName),
		"hostname":      snap.Hostname,
		"os":            snap.OS,
		"os_version":    snap.OSVersion,
		"arch":          snap.Arch,
		"cpu_model":     snap.CPUModel,
		"cpu_cores":     snap.CPUCores,
		"memory_bytes":  snap.MemoryTotalBytes,
		"mac_address":   mac,
		"form_factor":   snap.FormFactor(),
		"agent_version": AgentVersion,
		"capabilities":  caps,
		"machine_id":    identity.MachineID(ctx),
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return EnrollResult{}, err
	}

	endpoint := strings.TrimRight(strings.TrimSpace(serverURL), "/") + "/api/v1/agent/enroll"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return EnrollResult{}, err
	}
	req.Header.Set("Content-Type", "application/json")

	hc := &http.Client{Timeout: 15 * time.Second}
	resp, err := hc.Do(req)
	if err != nil {
		return EnrollResult{}, fmt.Errorf("enroll request failed: %w", err)
	}
	defer resp.Body.Close()
	respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<16))
	if resp.StatusCode != http.StatusCreated {
		return EnrollResult{}, fmt.Errorf("enrollment rejected (%d): %s", resp.StatusCode, strings.TrimSpace(string(respBody)))
	}
	var res EnrollResult
	if err := json.Unmarshal(respBody, &res); err != nil {
		return EnrollResult{}, fmt.Errorf("decode enroll response: %w", err)
	}
	return res, nil
}

func wsEndpoint(serverURL, path string) (string, error) {
	u, err := url.Parse(strings.TrimRight(serverURL, "/"))
	if err != nil {
		return "", err
	}
	switch u.Scheme {
	case "https":
		u.Scheme = "wss"
	case "http":
		u.Scheme = "ws"
	case "ws", "wss":
	default:
		return "", fmt.Errorf("unsupported server URL scheme %q", u.Scheme)
	}
	u.Path = strings.TrimRight(u.Path, "/") + path
	return u.String(), nil
}

type Runner struct {
	cfg     config.Config
	logger  *slog.Logger
	prober  *services.Prober
	browser *files.Browser
	upd     selfUpdate
	ci      *ci.Manager // outlives a connection: jobs keep running across one

	pauses *pause.Watcher // nil without EnablePauses

	security *security
	// workloads is set in the workload account; this agent then does nothing else.
	workloads *workloads.Manager
	tailnet   workloads.Tailnet
	portsMu   sync.Mutex
}

func NewRunner(cfg config.Config, logger *slog.Logger) *Runner {
	prober := services.NewProber(cfg.AllowServiceControl)
	prober.SetApps(cfg.Apps)
	return &Runner{
		security: newSecurity(cfg, logger),
		tailnet:  workloads.NewTailnet(),
		cfg:      cfg,
		logger:   logger,
		prober:   prober,
		browser:  files.NewBrowser(cfg.FileRoots, cfg.AllowFileWrite, filepath.Dir(config.DefaultPath())),
		ci: ci.New(ci.Options{Enabled: cfg.AllowCI, CPUs: cfg.CICPUs, MemoryMB: cfg.CIMemoryMB,
			MaxJobs: cfg.CIMaxJobs, Image: cfg.CIImage, AllowSudo: cfg.CIAllowSudo}, logger),
	}
}

// KeepPrivate closes the agent's configuration for the file browser.
func (r *Runner) KeepPrivate(configPath string) {
	r.browser = files.NewBrowser(r.cfg.FileRoots, r.cfg.AllowFileWrite, configPath, filepath.Dir(config.DefaultPath()))
}

// EnablePauses lets the agent explain times without reports. path keeps its notes.
func (r *Runner) EnablePauses(path string) { r.pauses = pause.New(path, metrics.BootTime) }

// EnableRelays lets the agent pass UDP on to workloads, and other ports beyond the
// tailnet as far as its owner allows. The paths keep the lists of ports.
func (r *Runner) EnableRelays(udp, home string) {
	r.tailnet.UDP = workloads.NewRelay(udp, r.logger)
	r.tailnet.Home = workloads.NewHome(home, r.cfg.WorkloadReach, ownNetworks, r.logger)
	r.security.collector.Relayed = r.tailnet.UDP.Listed
	r.security.collector.Opened = func() (out []posture.Opened) {
		for _, w := range r.tailnet.Home.Open() {
			out = append(out, posture.Opened{Port: w.Port, Protocol: cmp.Or(w.Protocol, "tcp"), Reach: w.Reach, Name: w.Name})
		}
		return out
	}
}

// ownNetworks are the addresses on cables and Wi-Fi, without those of containers,
// virtual machines and VPNs.
func ownNetworks(ctx context.Context) (out []netip.Prefix) {
	for _, i := range metrics.Interfaces(ctx) {
		if !i.Up || i.Kind != metrics.KindEthernet && i.Kind != metrics.KindWiFi {
			continue
		}
		for _, a := range i.IPv4 {
			if addr, err := netip.ParseAddr(a.IP); err == nil {
				out = append(out, netip.PrefixFrom(addr, a.Prefix))
			}
		}
	}
	return out
}

func (r *Runner) Run(parent context.Context) (err error) {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	if r.tailnet.UDP != nil && r.cfg.AllowWorkloads {
		done := make(chan struct{})
		go func() {
			var both sync.WaitGroup
			both.Go(func() { r.tailnet.UDP.Keep(ctx, r.tailnet.Addresses) })
			both.Go(func() { r.tailnet.Home.Keep(ctx, r.tailnet.Home.Addresses) })
			both.Wait()
			close(done)
		}()
		defer func() { cancel(); <-done }()
	}
	if r.pauses != nil {
		done := make(chan struct{})
		go func() { r.pauses.Run(ctx); close(done) }()
		defer func() { cancel(); <-done; r.pauses.Stop(errors.Is(err, ErrRestart)) }()
	}
	r.upd.stop = cancel // ends the connection and any backoff wait for a restart
	r.resumeUpdate()
	once := r.runOnce
	if r.workloads != nil {
		once = r.runWorkloads
		go r.workloads.Run(ctx) // with or without a connection
	}
	defer r.ci.Close() // also before an update restarts the agent
	attempt := 0
	for {
		if r.restartRequested() {
			return ErrRestart
		}
		if ctx.Err() != nil {
			return nil
		}
		started := time.Now()
		err := once(ctx)
		if r.restartRequested() {
			return ErrRestart
		}
		if errors.Is(err, ErrRevoked) {
			r.logger.Error("agent credentials were revoked; stopping reconnect loop. Re-enroll to resume.")
			return ErrRevoked
		}
		if ctx.Err() != nil {
			return nil
		}
		if r.pauses != nil {
			r.pauses.Lost(time.Now())
		}
		// A connection that held for a while starts the backoff over.
		if time.Since(started) > time.Minute {
			attempt = 0
		}
		attempt++
		delay := backoffDelay(attempt)
		r.logger.Warn("disconnected from control plane; reconnecting", "attempt", attempt, "delay", delay.String(), "error", err)
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			if r.restartRequested() {
				return ErrRestart
			}
			return nil
		case <-timer.C:
		}
	}
}

func backoffDelay(attempt int) time.Duration {
	base := 2.0 * math.Pow(1.8, float64(attempt-1))
	if base > 60 {
		base = 60
	}
	jitter := 0.8 + rand.Float64()*0.4 // ±20%
	return time.Duration(base*jitter*1000) * time.Millisecond
}

type envelope struct {
	Type      string          `json:"type"`
	ID        string          `json:"id,omitempty"`
	Timestamp time.Time       `json:"timestamp"`
	Payload   json.RawMessage `json:"payload,omitempty"`
}

// dial connects to the control plane. The returned function sends one message.
func (r *Runner) dial(ctx context.Context, path string) (*websocket.Conn, func(context.Context, any) error, error) {
	wsURL, err := wsEndpoint(r.cfg.ServerURL, path)
	if err != nil {
		return nil, nil, err
	}
	dialCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	conn, resp, err := websocket.Dial(dialCtx, wsURL, &websocket.DialOptions{
		HTTPHeader: http.Header{
			"Authorization": []string{"Bearer " + r.cfg.AgentToken},
		},
	})
	cancel()
	if err != nil {
		if resp != nil && resp.StatusCode == http.StatusUnauthorized {
			return nil, nil, ErrRevoked
		}
		return nil, nil, err
	}
	conn.SetReadLimit(8 << 20)

	var writeMu sync.Mutex
	return conn, func(sendCtx context.Context, v any) error {
		b, err := json.Marshal(v)
		if err != nil {
			return err
		}
		writeMu.Lock()
		defer writeMu.Unlock()
		wctx, wcancel := context.WithTimeout(sendCtx, 15*time.Second)
		defer wcancel()
		return conn.Write(wctx, websocket.MessageText, b)
	}, nil
}

// sendPauses sends the recent pauses now and whenever there is a new one.
func (r *Runner) sendPauses(ctx context.Context, send func(context.Context, any) error) {
	for {
		if list := r.pauses.Recent(); len(list) > 0 {
			raw, err := json.Marshal(map[string]any{"pauses": list})
			if err != nil || send(ctx, envelope{Type: "pauses", Timestamp: time.Now().UTC(), Payload: raw}) != nil {
				return
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-r.pauses.Changed():
		}
	}
}

func (r *Runner) runOnce(ctx context.Context) error {
	conn, sendJSON, err := r.dial(ctx, "/api/v1/agent/ws")
	if err != nil {
		return err
	}
	defer conn.Close(websocket.StatusNormalClosure, "shutdown")

	caps := r.capabilities()
	caps.Terminal, caps.Tunnels = r.cfg.AllowTerminal, r.cfg.AllowTunnels
	caps.Security, caps.SSHKeys, caps.Workloads = true, r.cfg.AllowSSHKeys, r.cfg.AllowWorkloads
	caps.WorkloadUDP = r.cfg.AllowWorkloads && r.tailnet.UDP != nil
	if r.cfg.AllowWorkloads && r.tailnet.Home != nil {
		caps.WorkloadReach = r.tailnet.Home.Allowed
	}
	screen := &screenProbe{address: vncAddress}
	sendHeartbeatForce := func(hbCtx context.Context, force bool) error {
		now := caps
		now.CI = r.ci.Capability(hbCtx, runtime.GOARCH)
		if now.Tunnels {
			ready := screen.Ready()
			now.ScreenReady = &ready
		}
		hb := CollectHeartbeat(hbCtx, now, r.prober, force)
		raw, err := json.Marshal(hb)
		if err != nil {
			return err
		}
		return sendJSON(hbCtx, envelope{
			Type:      "heartbeat",
			Timestamp: time.Now().UTC(),
			Payload:   raw,
		})
	}
	sendHeartbeat := func(hbCtx context.Context) error { return sendHeartbeatForce(hbCtx, false) }

	r.logger.Info("connected to control plane", "server", r.cfg.ServerURL, "device_id", r.cfg.DeviceID,
		"power_actions", r.cfg.AllowPowerActions, "service_control", r.cfg.AllowServiceControl)

	// Send immediate heartbeat so dashboard updates status and resolves any pending wake request.
	if err := sendHeartbeat(ctx); err != nil {
		return err
	}

	connCtx, connCancel := context.WithCancel(ctx)
	defer connCancel()

	if r.pauses != nil {
		r.pauses.Reached(time.Now())
		go r.sendPauses(connCtx, sendJSON)
	}
	go keepalive(connCtx, conn, connCancel)

	r.ci.SetSender(func(typ string, payload any) error {
		raw, err := json.Marshal(payload)
		if err != nil {
			return err
		}
		return sendJSON(connCtx, envelope{Type: typ, Timestamp: time.Now().UTC(), Payload: raw})
	})
	defer r.ci.SetSender(nil)

	interval := time.Duration(r.cfg.HeartbeatIntervalSeconds) * time.Second
	if interval < 5*time.Second {
		interval = 15 * time.Second
	}
	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-connCtx.Done():
				return
			case <-ticker.C:
				if err := sendHeartbeat(connCtx); err != nil {
					r.logger.Warn("heartbeat send failed", "error", err)
					connCancel()
					return
				}
			}
		}
	}()

	for {
		_, data, err := conn.Read(connCtx)
		if err != nil {
			return err
		}
		var env envelope
		if err := json.Unmarshal(data, &env); err != nil {
			continue
		}
		switch env.Type {
		case "revoked":
			return ErrRevoked

		case "welcome":
			r.reportUpdate(func(res actions.Result) error { return sendJSON(connCtx, actionResultEnvelope(res)) })

		case "ping":
			_ = sendJSON(connCtx, envelope{
				Type:      "pong",
				ID:        env.ID,
				Timestamp: time.Now().UTC(),
			})

		case "stream_open":
			var req streamRequest
			if err := json.Unmarshal(env.Payload, &req); err != nil {
				continue
			}
			go r.serveStream(connCtx, env.ID, req)

		case "ci_run":
			var req ci.Request
			if err := json.Unmarshal(env.Payload, &req); err != nil {
				continue
			}
			go r.ci.Start(connCtx, req)

		case "ci_cancel":
			var req struct {
				Name string `json:"name"`
			}
			if json.Unmarshal(env.Payload, &req) == nil {
				r.ci.Cancel(req.Name)
			}

		case "wake_relay":
			var req wake.Request
			if err := json.Unmarshal(env.Payload, &req); err != nil {
				continue
			}
			if err := wake.Send(req); err != nil {
				r.logger.Warn("wake relay failed", "mac", req.MAC, "error", err)
			} else {
				r.logger.Info("relayed wake packet", "mac", req.MAC)
			}

		case "info_request":
			var req struct {
				Kind   string          `json:"kind"`
				Params json.RawMessage `json:"params"`
			}
			if json.Unmarshal(env.Payload, &req) != nil {
				continue
			}
			go func() {
				raw, _ := json.Marshal(r.collectInfo(connCtx, req.Kind, req.Params))
				_ = sendJSON(connCtx, envelope{Type: "info_response", ID: env.ID, Timestamp: time.Now().UTC(), Payload: raw})
			}()

		case "file_request":
			var req files.Request
			if err := json.Unmarshal(env.Payload, &req); err != nil {
				continue
			}
			go func(id string, freq files.Request) {
				resp := r.browser.Handle(freq)
				raw, _ := json.Marshal(resp)
				_ = sendJSON(connCtx, envelope{
					Type:      "file_response",
					ID:        id,
					Timestamp: time.Now().UTC(),
					Payload:   raw,
				})
			}(env.ID, req)

		case "action_request":
			var req struct {
				ActionID   string          `json:"action_id"`
				ActionType string          `json:"action_type"`
				Params     services.Params `json:"params"`
			}
			if err := json.Unmarshal(env.Payload, &req); err != nil {
				continue
			}
			if req.ActionType == update.ActionType {
				r.startUpdate(connCtx, req.ActionID, caps, func(res actions.Result) error {
					return sendJSON(connCtx, actionResultEnvelope(res))
				}, func(message string) {
					_ = sendJSON(connCtx, actionProgressEnvelope(req.ActionID, message))
				})
				continue
			}
			if services.IsServiceAction(req.ActionType) {
				go func(id, actType string, params services.Params) {
					start := time.Now()
					r.logger.Info("service action requested", "action", actType, "service", params.Service, "target", params.Target)
					var status, msg string
					if !slices.Contains(caps.Actions, actType) {
						status, msg = "unsupported", "Service control is disabled on this agent (enable with --allow-service-control)"
					} else {
						actCtx, cancel := context.WithTimeout(connCtx, 2*time.Minute)
						status, msg = r.prober.Execute(actCtx, actType, params)
						cancel()
					}
					r.logger.Info("service action finished", "action", actType, "status", status, "message", msg)
					raw, _ := json.Marshal(actions.Result{
						ActionID: id, ActionType: actType, Status: status, Message: msg,
						DurationMs: time.Since(start).Milliseconds(),
					})
					_ = sendJSON(connCtx, envelope{Type: "action_result", ID: id, Timestamp: time.Now().UTC(), Payload: raw})
					// Publish the new service state right away instead of waiting for the next tick.
					_ = sendHeartbeatForce(connCtx, true)
				}(req.ActionID, req.ActionType, req.Params)
				continue
			}
			go func(id, actType string) {
				if actType == "refresh_metrics" {
					start := time.Now()
					err := sendHeartbeatForce(connCtx, true)
					res := actions.Result{
						ActionID:   id,
						ActionType: actType,
						Status:     "succeeded",
						Message:    "Metrics snapshot refreshed",
						DurationMs: time.Since(start).Milliseconds(),
					}
					if err != nil {
						res.Status = "failed"
						res.Message = err.Error()
					}
					raw, _ := json.Marshal(res)
					_ = sendJSON(connCtx, envelope{Type: "action_result", ID: id, Timestamp: time.Now().UTC(), Payload: raw})
					return
				}
				res := actions.Execute(connCtx, id, actType, r.cfg.Allow(), func() {
					_ = sendJSON(connCtx, envelope{Type: "prepare_sleep", Timestamp: time.Now().UTC()})
				})
				raw, _ := json.Marshal(res)
				_ = sendJSON(connCtx, envelope{Type: "action_result", ID: id, Timestamp: time.Now().UTC(), Payload: raw})
			}(req.ActionID, req.ActionType)
		}
	}
}

// collectInfo answers the fixed set of questions the dashboard asks.
func (r *Runner) collectInfo(ctx context.Context, kind string, params json.RawMessage) any {
	switch kind {
	case "security", "reach", "helper", "helper_status", "ssh_keys":
		return r.security.answer(ctx, kind, params)
	case "workload_ports":
		return r.openPorts(ctx, params)
	case "processes":
		procs, err := services.TopProcesses(ctx, 40)
		if err != nil {
			return map[string]any{"error": err.Error()}
		}
		return map[string]any{"processes": procs}
	case "screen_lock":
		return map[string]any{"locked": actions.ScreenLocked(ctx)}
	case "logs":
		return map[string]any{"lines": logbuf.Lines()}
	}
	return map[string]any{"error": "unknown request"}
}

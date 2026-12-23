package api

// Fleet care: labels, keeping services running, on-device information and one
// list of everything that needs attention.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"time"

	"github.com/vctr/compute-hub/services/core/internal/actions"
	"github.com/vctr/compute-hub/services/core/internal/audit"
	"github.com/vctr/compute-hub/services/core/internal/auth"
	"github.com/vctr/compute-hub/services/core/internal/model"
	"github.com/vctr/compute-hub/services/core/internal/releases"
	"github.com/vctr/compute-hub/services/core/internal/selfupdate"
	"github.com/vctr/compute-hub/services/core/internal/store"
)

const (
	restoreAttempts = 3
	restoreWindow   = 30 * time.Minute
)

func (s *Server) registerFleetRoutes() {
	handle := func(pattern string, role model.Role, fn http.HandlerFunc) {
		s.mux.Handle(pattern, s.requireAuth(role, fn))
	}
	handle("PUT /api/v1/devices/{id}/labels", model.RoleOperator, s.handleSetLabels)
	handle("GET /api/v1/devices/{id}/watches", model.RoleViewer, s.handleListWatches)
	handle("PUT /api/v1/devices/{id}/watches", model.RoleOperator, s.handleSetWatch)
	handle("GET /api/v1/diagnostics", model.RoleViewer, s.handleDiagnostics)
	// Process lists and logs can reveal private things: a signed-in person only.
	s.mux.Handle("GET /api/v1/devices/{id}/processes", s.requireSession(model.RoleOperator, http.HandlerFunc(s.handleDeviceInfo("processes"))))
	s.mux.Handle("GET /api/v1/devices/{id}/agent-logs", s.requireSession(model.RoleAdmin, http.HandlerFunc(s.handleDeviceInfo("logs"))))
}

func (s *Server) handleSetLabels(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Group string   `json:"group"`
		Tags  []string `json:"tags"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_body", "Invalid JSON payload")
		return
	}
	id := r.PathValue("id")
	if _, err := s.store.GetDevice(r.Context(), id); err != nil {
		writeError(w, http.StatusNotFound, "not_found", "Device not found")
		return
	}
	if err := s.store.SetDeviceLabels(r.Context(), id, req.Group, req.Tags); err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to save")
		return
	}
	dev, err := s.store.GetDevice(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to load device")
		return
	}
	s.hub.Broadcast("device.updated", dev)
	writeJSON(w, http.StatusOK, map[string]any{"device": dev})
}

func (s *Server) handleListWatches(w http.ResponseWriter, r *http.Request) {
	list, err := s.store.Watches(r.Context(), r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to load")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"watches": list})
}

func (s *Server) handleSetWatch(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Service string `json:"service"`
		Target  string `json:"target"`
		Enabled bool   `json:"enabled"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_body", "Invalid JSON payload")
		return
	}
	if req.Service == "process" || actions.ValidateServiceParams("service_start", actions.ServiceParams{Service: req.Service, Target: req.Target}) != nil {
		writeError(w, http.StatusBadRequest, "invalid_params", "This cannot be kept running")
		return
	}
	dev, err := s.store.GetDevice(r.Context(), r.PathValue("id"))
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "not_found", "Device not found")
		return
	}
	if req.Enabled {
		def, _ := actions.Lookup("service_start")
		if _, err := checkServiceTarget(dev, def, actions.ServiceParams{Service: req.Service, Target: req.Target}); err != nil {
			writeError(w, http.StatusConflict, "service_control_unavailable", err.Error())
			return
		}
	}
	if err := s.store.SetWatch(r.Context(), dev.ID, req.Service, req.Target, req.Enabled); err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to save")
		return
	}
	u := userFromCtx(r)
	s.audit.Record(r.Context(), audit.Entry{
		ActorUserID: &u.ID, ActorEmail: u.Email, ActorType: actorTypeFromCtx(r), DeviceID: &dev.ID,
		Action: "device.watch", ResourceType: "device", ResourceID: dev.ID, Outcome: "success",
		IPAddress: audit.ClientIP(r), UserAgent: r.UserAgent(),
		Details: map[string]any{"service": req.Service, "target": req.Target, "keep_running": req.Enabled},
	})
	w.WriteHeader(http.StatusNoContent)
}

// serviceState reports whether a watched item runs, and whether it is known.
func serviceState(dev model.Device, service, target string) (running, known bool) {
	svc, ok := store.FindService(dev, service)
	if !ok {
		return false, false
	}
	switch service {
	case "docker":
		if svc.Status != "running" {
			return false, false // the engine is down; starting a container cannot work
		}
		for _, c := range svc.Containers {
			if c.ID == target {
				return c.State == "running", true
			}
		}
		return false, false
	case "app":
		for _, a := range svc.Apps {
			if a.ID == target {
				return a.State == "running", a.State == "running" || a.State == "stopped"
			}
		}
		return false, false
	}
	return svc.Status == "running", svc.Status == "running" || svc.Status == "stopped"
}

// restoreWatched starts watched services that stopped, a few times at most, so a
// broken program is not restarted forever.
func (s *Server) restoreWatched(ctx context.Context, dev model.Device) {
	if !slices.Contains(dev.Capabilities.Actions, "service_start") {
		return
	}
	watches, err := s.store.Watches(ctx, dev.ID)
	if err != nil || len(watches) == 0 {
		return
	}
	now := time.Now().UTC()
	for _, w := range watches {
		running, known := serviceState(dev, w.Service, w.Target)
		if !known {
			continue
		}
		expired := now.Sub(w.LastAttempt) > restoreWindow
		if running {
			// Stable for a while: the attempts count anew.
			if w.Attempts > 0 && now.Sub(w.LastAttempt) > 5*time.Minute {
				w.Attempts, w.LastAttempt = 0, time.Time{}
				_ = s.store.SetWatchAttempts(ctx, w)
			}
			continue
		}
		if (w.Attempts >= restoreAttempts && !expired) || now.Sub(w.LastAttempt) < 2*time.Minute {
			continue
		}
		if busy, err := s.store.HasInFlightAction(ctx, dev.ID, "service_start"); err != nil || busy {
			return
		}
		if expired {
			w.Attempts = 0
		}
		w.Attempts, w.LastAttempt = w.Attempts+1, now
		if err := s.store.SetWatchAttempts(ctx, w); err != nil {
			return
		}
		s.sendServiceStart(ctx, dev, w)
		return // one at a time
	}
}

func (s *Server) sendServiceStart(ctx context.Context, dev model.Device, w store.Watch) {
	params, _ := json.Marshal(actions.ServiceParams{Service: w.Service, Target: w.Target})
	a, err := s.store.CreateDeviceAction(ctx, model.DeviceAction{
		DeviceID: dev.ID, ActionType: "service_start", RequestedByEmail: "auto-restore", Params: params,
		Status: "dispatched", Message: fmt.Sprintf("Restarting a stopped service (attempt %d)", w.Attempts),
	})
	if err != nil {
		return
	}
	s.hub.Broadcast("action.updated", a)
	s.audit.Record(ctx, audit.Entry{
		ActorType: "system", DeviceID: &dev.ID, Action: "device.action.service_start", ResourceType: "device_action",
		ResourceID: a.ID, Outcome: "success", Details: map[string]any{"service": w.Service, "target": w.Target, "auto_restore": true},
	})
	if err := s.hub.SendToAgent(ctx, dev.ID, map[string]any{
		"type": "action_request", "id": a.ID, "timestamp": time.Now().UTC(),
		"payload": map[string]any{"action_id": a.ID, "action_type": "service_start", "params": json.RawMessage(params)},
	}); err != nil {
		if done, err := s.store.CompleteDeviceAction(ctx, a.ID, "failed", err.Error(), nil); err == nil {
			s.hub.Broadcast("action.updated", done)
		}
	}
}

func (s *Server) handleDeviceInfo(kind string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		dev, err := s.store.GetDevice(r.Context(), r.PathValue("id"))
		if err != nil {
			writeError(w, http.StatusNotFound, "not_found", "Device not found")
			return
		}
		if !s.hub.IsAgentConnected(dev.ID) {
			writeError(w, http.StatusConflict, "device_offline", "The device is offline")
			return
		}
		raw, err := s.hub.RequestInfo(r.Context(), dev.ID, auth.GenerateID("inf"), kind, 10*time.Second)
		if err != nil {
			writeError(w, http.StatusGatewayTimeout, "no_answer", "The device did not answer. Agents before 0.7 cannot report this.")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(raw)
	}
}

type issue struct {
	Severity string `json:"severity"` // "error", "warning" or "info"
	DeviceID string `json:"device_id,omitempty"`
	Title    string `json:"title"`
	Detail   string `json:"detail"`
}

// deviceIssues lists what is wrong with one device, from what it last reported.
func (s *Server) deviceIssues(ctx context.Context, d model.Device, release string) []issue {
	out := []issue{}
	add := func(sev, title, detail string) {
		out = append(out, issue{Severity: sev, DeviceID: d.ID, Title: d.Name + ": " + title, Detail: detail})
	}
	online := s.hub.IsAgentConnected(d.ID)
	if m := d.Metrics; m != nil {
		if m.DiskTotalBytes != nil && m.DiskUsedBytes != nil && *m.DiskTotalBytes > 0 {
			if used := 100 * *m.DiskUsedBytes / *m.DiskTotalBytes; used >= 90 {
				add("warning", "disk almost full", fmt.Sprintf("%d%% of the system disk is used.", used))
			}
		}
		if m.BatteryPercent != nil && *m.BatteryPercent < 15 && m.OnACPower != nil && !*m.OnACPower && online {
			add("warning", "battery low", fmt.Sprintf("%.0f%% left and not charging.", *m.BatteryPercent))
		}
	}
	if releases.Newer(release, d.AgentVersion) {
		add("info", "agent is outdated", "Running "+d.AgentVersion+", "+release+" is available under Settings, Updates.")
	}
	if q, ok, err := s.store.QueuedUpdate(ctx, d.ID); err == nil && ok && q.ActionStatus != "" && q.ActionStatus != "dispatched" && releases.Newer(q.TargetVersion, d.AgentVersion) {
		add("error", "update failed", q.ActionMessage)
	}
	watches, _ := s.store.Watches(ctx, d.ID)
	for _, w := range watches {
		name := w.Service
		if svc, ok := store.FindService(d, w.Service); ok {
			for _, a := range svc.Apps {
				if a.ID == w.Target {
					name = a.Name
				}
			}
			for _, c := range svc.Containers {
				if c.ID == w.Target {
					name = c.Name
				}
			}
		}
		if running, known := serviceState(d, w.Service, w.Target); online && known && !running {
			detail := "It is being restarted."
			if w.Attempts >= restoreAttempts {
				detail = fmt.Sprintf("%d restarts did not help. Check it on the device.", restoreAttempts)
			}
			add("error", name+" stopped", detail)
		}
	}
	return out
}

func (s *Server) handleDiagnostics(w http.ResponseWriter, r *http.Request) {
	devices, err := s.store.ListDevices(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to load devices")
		return
	}
	rel, _ := releases.Load(s.cfg.ReleaseDir)
	issues := []issue{}
	for _, d := range devices {
		if !d.IsDemo && d.AgentVersion != "" {
			issues = append(issues, s.deviceIssues(r.Context(), d, rel.Version)...)
		}
	}
	if st := selfupdate.ReadStatus(s.cfg.UpdatesDir); st.State == selfupdate.StateRolledBack || st.State == selfupdate.StateFailed {
		issues = append(issues, issue{Severity: "error", Title: "The last server update did not complete", Detail: st.Message})
	}
	order := map[string]int{"error": 0, "warning": 1, "info": 2}
	slices.SortStableFunc(issues, func(a, b issue) int { return order[a.Severity] - order[b.Severity] })
	writeJSON(w, http.StatusOK, map[string]any{"issues": issues})
}

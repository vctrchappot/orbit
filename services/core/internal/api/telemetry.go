package api

import (
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/vctr/compute-hub/services/core/internal/actions"
	"github.com/vctr/compute-hub/services/core/internal/model"
	"github.com/vctr/compute-hub/services/core/internal/store"
)

// checkServiceTarget verifies, against the agent's latest report, that the
// requested service exists, advertises the control, and that the target
// (container or model) is one the agent actually reported. It returns a
// human-readable label for the audit log.
func checkServiceTarget(dev model.Device, def actions.Definition, p actions.ServiceParams) (string, error) {
	// Processes are not part of the report; the agent checks pid, name and owner.
	if p.Service == "process" {
		if !slices.Contains(dev.Capabilities.Actions, def.ID) {
			return "", errors.New("service control is not enabled on this device")
		}
		return p.Target, nil
	}
	svc, ok := store.FindService(dev, p.Service)
	if !ok || svc.Status == "not_installed" {
		return "", fmt.Errorf("%s is not installed on %s", p.Service, dev.Name)
	}
	if !slices.Contains(svc.Controls, def.Control) {
		if svc.ControlNote != "" {
			return "", errors.New(svc.ControlNote)
		}
		return "", fmt.Errorf("the agent does not offer '%s' for %s", def.Control, svc.Name)
	}
	switch {
	case p.Service == "app":
		for _, a := range svc.Apps {
			if a.ID == p.Target {
				return a.Name, nil
			}
		}
		return "", errors.New("that application is not registered on the device")
	case p.Service == "docker":
		for _, c := range svc.Containers {
			if c.ID == p.Target || strings.HasPrefix(c.ID, p.Target) {
				return c.Name, nil
			}
		}
		return "", errors.New("that container is not in the device's latest report; refresh and try again")
	case def.ID == "model_unload":
		if svc.Status != "running" {
			return "", errors.New("Ollama is not running")
		}
		for _, m := range svc.Models {
			if m.Name == p.Target {
				return m.Name, nil
			}
		}
		return "", fmt.Errorf("model %q is not loaded according to the latest report", p.Target)
	}
	return svc.Name, nil
}

func (s *Server) handleDeviceMetricHistory(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	rng := r.URL.Query().Get("range")
	if rng == "" {
		rng = "1h"
	}
	spec, ok := store.HistoryRanges[rng]
	if !ok {
		writeError(w, http.StatusBadRequest, "invalid_range", "range must be one of 1h, 6h, 24h, 7d")
		return
	}
	dev, err := s.store.GetDevice(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "not_found", "Device not found")
		return
	} else if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to load device")
		return
	}
	now := time.Now().UTC()
	points, err := s.store.MetricHistory(r.Context(), id, now.Add(-spec.Span), spec.Bucket)
	if err == nil {
		points, err = s.store.AddPowerHistory(r.Context(), id, now.Add(-spec.Span), spec.Bucket, points)
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to load metric history")
		return
	}
	// Heartbeats older than the retention are gone, which is not the same as offline.
	since := now.Add(-spec.Span)
	if keep := s.cfg.MetricsRetention; keep > 0 && keep < spec.Span {
		since = now.Add(-keep)
	}
	online := []store.Span{}
	var uptime *store.Uptime
	if !dev.IsDemo {
		spans, err := s.store.DeviceOnlineSpans(r.Context(), id, since, s.cfg.HeartbeatTimeout)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal_error", "Failed to load the uptime")
			return
		}
		online = append(online, spans...)
		uptime = store.CountUptime(spans, since, now, dev.AgentEnrolledAt, dev.Status == model.StatusOnline, s.cfg.HeartbeatTimeout)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"range":           rng,
		"bucket_seconds":  int(spec.Bucket.Seconds()),
		"from":            now.Add(-spec.Span),
		"to":              now,
		"retention_hours": int(s.cfg.MetricsRetention.Hours()),
		"points":          points,
		"online":          online,
		"uptime":          uptime,
	})
}

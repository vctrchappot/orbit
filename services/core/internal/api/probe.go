package api

import (
	"errors"
	"net/http"
	"sync"

	"github.com/vctr/compute-hub/services/core/internal/audit"
	"github.com/vctr/compute-hub/services/core/internal/model"
	"github.com/vctr/compute-hub/services/core/internal/probe"
	"github.com/vctr/compute-hub/services/core/internal/store"
)

func (s *Server) handleProbeDevice(w http.ResponseWriter, r *http.Request) {
	u := userFromCtx(r)
	id := r.PathValue("id")
	dev, err := s.store.GetDevice(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "not_found", "Device not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to load device")
		return
	}
	if dev.IsDemo {
		writeError(w, http.StatusUnprocessableEntity, "demo_device", "Network reachability probes are disabled for demo devices.")
		return
	}

	res := probe.ProbeDevice(r.Context(), dev)
	s.hub.Broadcast("device.probed", res)
	s.audit.Record(r.Context(), audit.Entry{
		ActorUserID:  &u.ID,
		ActorEmail:   u.Email,
		ActorType:    actorTypeFromCtx(r),
		DeviceID:     &dev.ID,
		Action:       "device.probe",
		ResourceType: "device",
		ResourceID:   dev.ID,
		Outcome:      "success",
		IPAddress:    audit.ClientIP(r),
		Details:      map[string]any{"reachable": res.Reachable, "summary": res.Summary},
	})
	writeJSON(w, http.StatusOK, map[string]any{"probe": res})
}

func (s *Server) handleProbeAllNetwork(w http.ResponseWriter, r *http.Request) {
	u := userFromCtx(r)
	devices, err := s.store.ListDevices(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to list devices")
		return
	}
	var realDevs []model.Device
	for _, d := range devices {
		if !d.IsDemo {
			realDevs = append(realDevs, d)
		}
	}

	results := make([]probe.DeviceProbe, len(realDevs))
	sem := make(chan struct{}, 8)
	var wg sync.WaitGroup
	for i, d := range realDevs {
		wg.Add(1)
		go func(idx int, dev model.Device) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			res := probe.ProbeDevice(r.Context(), dev)
			results[idx] = res
			s.hub.Broadcast("device.probed", res)
		}(i, d)
	}
	wg.Wait()

	s.audit.Record(r.Context(), audit.Entry{
		ActorUserID:  &u.ID,
		ActorEmail:   u.Email,
		ActorType:    actorTypeFromCtx(r),
		Action:       "network.probe_all",
		ResourceType: "network",
		Outcome:      "success",
		IPAddress:    audit.ClientIP(r),
		Details:      map[string]any{"probed_count": len(results)},
	})
	writeJSON(w, http.StatusOK, map[string]any{"probes": results})
}

package api

// Who else than the tailnet may use an application. Nobody, until an administrator
// opens one way in, and only as far as the owner of the device allowed it there.

import (
	"context"
	"errors"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/vctr/compute-hub/services/core/internal/store"
	"github.com/vctr/compute-hub/services/core/internal/workloads"
)

// reachPatience is how long a person waits for the device.
const reachPatience = 10 * time.Second

// handleWorkloadReach opens or closes one way in at a time. Opening needs the
// password; closing does not, so that it is always quick.
func (s *Server) handleWorkloadReach(w http.ResponseWriter, r *http.Request) {
	dev, ok := s.workloadDevice(w, r)
	if !ok {
		return
	}
	var req struct {
		Port     int    `json:"port"`
		Protocol string `json:"protocol"`
		// Reach is tailnet, home or public.
		Reach    string `json:"reach"`
		Password string `json:"password"`
		Confirm  bool   `json:"confirm"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_body", "Invalid JSON payload")
		return
	}
	if req.Protocol == "tcp" {
		req.Protocol = ""
	}
	reach := req.Reach
	switch reach {
	case "tailnet":
		reach = ""
	case workloads.ReachHome, workloads.ReachPublic:
	default:
		writeError(w, http.StatusBadRequest, "invalid_reach", "Choose tailnet, home or public")
		return
	}
	if reach != "" {
		if !req.Confirm {
			writeError(w, http.StatusBadRequest, "confirmation_required", "Opening a port beyond the tailnet requires confirm=true")
			return
		}
		if !s.confirmPassword(w, r, req.Password) {
			return
		}
		if !workloads.ReachAllowed(dev.Capabilities.WorkloadReach, reach) {
			writeError(w, http.StatusConflict, "reach_not_allowed", "This device does not allow that. Its owner can allow it there with: compute-hub-agent configure --workload-reach "+reach+", then restart the agent. If the agent does not know this, update it first.")
			return
		}
	}
	row, ok := s.changeReach(w, r, req.Port, req.Protocol, reach)
	if !ok {
		return
	}
	// The answer comes after the device's when that is quick, so that nobody believes
	// too early that a port is closed.
	done := make(chan struct{})
	go func() {
		s.openWorkloadPorts(context.WithoutCancel(r.Context()), dev.ID)
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(reachPatience): // the answer then says that it is not confirmed
	}
	writeJSON(w, http.StatusOK, map[string]any{"workload": s.viewWorkload(row)})
}

// changeReach saves it, or answers for the caller.
func (s *Server) changeReach(w http.ResponseWriter, r *http.Request, port int, protocol, reach string) (store.WorkloadRow, bool) {
	s.workloads.change.Lock()
	defer s.workloads.change.Unlock()
	row, ok := s.workload(w, r)
	if !ok {
		return row, false
	}
	row.Access = slices.Clone(row.Access)
	i := slices.IndexFunc(row.Access, func(a workloads.Access) bool { return a.Port == port && a.Protocol == protocol })
	if i < 0 {
		writeError(w, http.StatusNotFound, "not_found", "This workload has no such way in")
		return row, false
	}
	way := &row.Access[i]
	if way.Web && reach == workloads.ReachPublic && !slices.Contains(workloads.FunnelPorts, way.Port) {
		writeError(w, http.StatusConflict, "funnel_port", "Tailscale opens web pages to the internet on port "+strconv.Itoa(workloads.FunnelPorts[0])+" or "+
			strconv.Itoa(workloads.FunnelPorts[1])+" only. Change the port of this way in first.")
		return row, false
	}
	before := way.Reach
	way.Reach = reach
	if before != reach {
		if err := s.store.SetWorkloadAccess(r.Context(), row); errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusConflict, "being_removed", "This workload is being removed")
			return row, false
		} else if err != nil {
			writeError(w, http.StatusInternalServerError, "internal_error", "Failed to save the change")
			return row, false
		}
		if reach == "" {
			s.stillOpen(row.DeviceID, way.Door(), before)
		}
		action, details := "workload.exposed", map[string]any{"name": row.Name, "way": way.Name, "port": way.Port, "protocol": protocolName(way.Protocol), "reach": reachName(reach)}
		if reach == "" {
			action = "workload.unexposed"
		}
		s.auditSecurity(r, row.DeviceID, action, "workload", row.ID, details)
	}
	return row, true
}

// stillOpen remembers that a way in was open until the device says otherwise, also
// when nothing was heard from it since Orbit started.
func (s *Server) stillOpen(deviceID string, door workloads.Door, reach string) {
	s.workloads.mu.Lock()
	defer s.workloads.mu.Unlock()
	state := s.workloads.ports[deviceID]
	if _, known := state.byPort[door]; known {
		return
	}
	state.byPort = maps.Clone(state.byPort)
	if state.byPort == nil {
		state.byPort = map[workloads.Door]workloads.PortResult{}
	}
	state.byPort[door] = workloads.PortResult{Reach: reach, Error: "The device has not said yet whether this is open"}
	s.workloads.ports[deviceID] = state
}

func protocolName(p string) string {
	if p == "" {
		return "tcp"
	}
	return p
}

// keepReach takes over who may use a way in when the settings of an application
// change, as long as it still leads to the same port of the same container.
func keepReach(before, after store.WorkloadRow) []workloads.Access {
	out := slices.Clone(after.Access)
	same := func(a, b workloads.Way) bool {
		return a.Container == b.Container && a.ContainerPort == b.ContainerPort && a.Port == b.Port && a.Web == b.Web && a.Protocol == b.Protocol
	}
	for _, old := range before.Access {
		if old.Reach == "" {
			continue
		}
		from := workloads.Ways(before.Containers, []workloads.Access{old})
		for i, a := range out {
			to := workloads.Ways(after.Containers, []workloads.Access{a})
			if len(from) == 1 && len(to) == 1 && same(from[0], to[0]) {
				out[i].Reach = old.Reach
			}
		}
	}
	return out
}

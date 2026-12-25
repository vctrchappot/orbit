package api

import (
	"net/http"
	"time"

	"github.com/vctr/compute-hub/services/core/internal/model"
	"github.com/vctr/compute-hub/services/core/internal/store"
	"github.com/vctr/compute-hub/services/core/internal/workflows"
)

const (
	timelinePast   = 18 * time.Hour
	timelineFuture = 24 * time.Hour
)

// handleTimeline answers when each device was online and which workflow starts
// are already scheduled. Both come from records; nothing is estimated.
func (s *Server) handleTimeline(w http.ResponseWriter, r *http.Request) {
	now := time.Now()
	devices, err := s.store.ListDevices(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to load devices")
		return
	}
	since := now.Add(-timelinePast)
	spans, err := s.store.OnlineSpans(r.Context(), since, s.cfg.HeartbeatTimeout)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to load the timeline")
		return
	}
	list, err := s.store.ListWorkflows(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to load workflows")
		return
	}
	why, err := s.store.PauseRecords(r.Context(), since)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to load the timeline")
		return
	}
	gaps := map[string][]store.Pause{}
	online := map[string][]store.Span{}
	uptime := map[string]*store.Uptime{}
	for _, d := range devices {
		if d.IsDemo {
			continue
		}
		online[d.ID] = spans[d.ID]
		if online[d.ID] == nil {
			online[d.ID] = []store.Span{}
		}
		if up := store.CountUptime(spans[d.ID], since, now, d.AgentEnrolledAt, d.Status == model.StatusOnline, s.cfg.HeartbeatTimeout); up != nil {
			uptime[d.ID] = up
			var boot *time.Time
			if d.Metrics != nil {
				if at, err := time.Parse(time.RFC3339, d.Metrics.BootTime); err == nil {
					boot = &at
				}
			}
			gaps[d.ID] = why.Gaps(d.ID, spans[d.ID], up.From, now, boot, d.Status == model.StatusOnline, s.cfg.HeartbeatTimeout)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"from": since.UTC(), "to": now.UTC(), "online": online, "uptime": uptime, "gaps": gaps,
		"planned": workflows.Upcoming(list, now, now.Add(timelineFuture)),
	})
}

func (s *Server) registerTimelineRoutes() {
	s.mux.Handle("GET /api/v1/timeline", s.requireAuth(model.RoleViewer, http.HandlerFunc(s.handleTimeline)))
}

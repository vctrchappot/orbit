package api

import (
	"context"
	"errors"
	"net/http"
	"os"
	"strings"

	"github.com/vctr/compute-hub/services/core/internal/audit"
	"github.com/vctr/compute-hub/services/core/internal/ci"
	"github.com/vctr/compute-hub/services/core/internal/model"
	"github.com/vctr/compute-hub/services/core/internal/store"
	"github.com/vctr/compute-hub/services/core/internal/wake"
)

func (s *Server) newCI() *ci.Manager {
	host, _ := os.Hostname()
	return &ci.Manager{
		Store: s.store, Hub: s.hub, Audit: s.audit, Logger: s.logger, Dir: s.cfg.CIDir,
		API: s.cfg.GitHubAPI, Hostname: host,
		Wake: func(ctx context.Context, dev model.Device) error {
			_, err := (&wake.Dispatcher{Store: s.store, Hub: s.hub, Sender: s.wol, Broadcast: s.cfg.WolBroadcast, Port: s.cfg.WolPort}).
				Wake(ctx, dev, nil, "ci")
			return err
		},
		Suspend: s.workflows.SleepWhenIdle,
	}
}

func (s *Server) registerCIRoutes() {
	s.mux.Handle("GET /api/v1/ci", s.requireAuth(model.RoleViewer, http.HandlerFunc(s.handleCIOverview)))
	// Build output can contain anything the build prints, so it needs a session.
	s.mux.Handle("GET /api/v1/ci/runners/{name}/log", s.requireSession(model.RoleOperator, http.HandlerFunc(s.handleCILog)))
	s.mux.Handle("POST /api/v1/ci/runners/{name}/cancel", s.requireSession(model.RoleOperator, http.HandlerFunc(s.handleCICancel)))
	s.mux.Handle("PUT /api/v1/ci/settings", s.requireSession(model.RoleAdmin, http.HandlerFunc(s.handleCISettings)))
	s.mux.Handle("PUT /api/v1/ci/nodes/{id}", s.requireSession(model.RoleAdmin, http.HandlerFunc(s.handleCINode)))
}

type ciNodeRow struct {
	DeviceID   string             `json:"device_id"`
	Name       string             `json:"name"`
	Online     bool               `json:"online"`
	Primary    bool               `json:"primary"`
	Enabled    bool               `json:"enabled"`
	CI         model.CICapability `json:"ci"`
	ActiveJobs int                `json:"active_jobs"`
}

func (s *Server) handleCIOverview(w http.ResponseWriter, r *http.Request) {
	nodes, _, err := s.ci.Nodes(r.Context())
	jobs, err2 := s.store.CIJobs(r.Context(), 30)
	runners, err3 := s.store.CIRunners(r.Context(), 30)
	if err := errors.Join(err, err2, err3); err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to load CI state")
		return
	}
	rows := []ciNodeRow{}
	for _, n := range nodes {
		rows = append(rows, ciNodeRow{n.DeviceID, n.Name, n.Online, n.Primary, n.Enabled, n.CI, n.Jobs})
	}
	set := s.ci.Settings()
	lastErr, polled := s.ci.State()
	out := map[string]any{
		"settings": map[string]any{"repo": set.Repo, "has_token": set.Token != "", "enabled": set.Enabled, "suspend_minutes": set.SuspendMinutes},
		"error":    lastErr, "jobs": jobs, "runners": runners, "nodes": rows, "sizes": ci.Sizes,
	}
	if !polled.IsZero() {
		out["polled_at"] = polled
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) auditCI(r *http.Request, action, resource, outcome string, details map[string]any) {
	u := userFromCtx(r)
	s.audit.Record(context.WithoutCancel(r.Context()), audit.Entry{
		ActorUserID: &u.ID, ActorEmail: u.Email, ActorType: "user", Action: action, ResourceType: "ci",
		ResourceID: resource, Outcome: outcome, IPAddress: audit.ClientIP(r), UserAgent: r.UserAgent(), Details: details,
	})
}

func (s *Server) handleCISettings(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ci.Settings
		Password string `json:"password"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_body", "Invalid JSON payload")
		return
	}
	// Whoever sets the repository decides which code runs on the devices.
	if !s.confirmPassword(w, r, req.Password) {
		return
	}
	next := req.Settings
	next.Repo, next.Token = strings.TrimSpace(next.Repo), strings.TrimSpace(next.Token)
	if next.Enabled {
		token := next.Token
		if old := s.ci.Settings(); token == "" && old.Repo == next.Repo {
			token = old.Token
		}
		private, err := (&ci.GitHub{API: s.cfg.GitHubAPI, Repo: next.Repo, Token: token}).Private(r.Context())
		if err != nil {
			writeError(w, http.StatusBadGateway, "check_failed", "Could not read the repository: "+err.Error())
			return
		}
		// Anyone could open a pull request against a public repository and run
		// code on the user's machines.
		if !private {
			writeError(w, http.StatusUnprocessableEntity, "public_repository", "Only private repositories may use your devices as runners")
			return
		}
	}
	if err := s.ci.SaveSettings(next); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_settings", err.Error())
		return
	}
	s.auditCI(r, "ci.settings", next.Repo, "success", map[string]any{"enabled": next.Enabled, "suspend_minutes": next.SuspendMinutes})
	s.hub.Broadcast("ci.updated", map[string]any{})
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleCINode(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Enabled bool  `json:"enabled"`
		Primary *bool `json:"primary"`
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
	if err := s.store.SetCINode(r.Context(), id, req.Enabled, req.Primary); err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to save the node")
		return
	}
	s.auditCI(r, "ci.node", id, "success", map[string]any{"enabled": req.Enabled, "primary": req.Primary})
	s.hub.Broadcast("ci.updated", map[string]any{})
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleCILog(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	runner, err := s.store.CIRunner(r.Context(), name)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "not_found", "Runner not found")
		return
	}
	lines, err2 := s.store.CILog(r.Context(), name)
	if err := errors.Join(err, err2); err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to load the log")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"runner": runner, "lines": lines})
}

func (s *Server) handleCICancel(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	err := s.ci.Cancel(r.Context(), name, userFromCtx(r).Email)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "not_found", "Runner not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to stop the runner")
		return
	}
	s.auditCI(r, "ci.runner.cancelled", name, "success", nil)
	w.WriteHeader(http.StatusNoContent)
}

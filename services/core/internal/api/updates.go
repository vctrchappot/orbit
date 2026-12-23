package api

// Fleet updates: the signed server release and the agents that follow it.
// Installing software stays a human decision, so only browser sessions are accepted.

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os/exec"
	"slices"
	"strings"
	"time"

	"github.com/vctr/compute-hub/services/core/internal/audit"
	"github.com/vctr/compute-hub/services/core/internal/auth"
	"github.com/vctr/compute-hub/services/core/internal/model"
	"github.com/vctr/compute-hub/services/core/internal/releases"
	"github.com/vctr/compute-hub/services/core/internal/selfupdate"
	"github.com/vctr/compute-hub/services/core/internal/store"
)

const updateAction = "update_agent"

func (s *Server) registerUpdateRoutes() {
	handle := func(pattern string, fn http.HandlerFunc) {
		s.mux.Handle(pattern, s.requireSession(model.RoleAdmin, fn))
	}
	handle("POST /api/v1/system/backup", s.handleBackupDownload)
	handle("PUT /api/v1/system/updates/policy", s.handleUpdatePolicy)
	handle("GET /api/v1/system/updates", s.handleUpdateOverview)
	handle("POST /api/v1/system/updates/check", s.handleUpdateCheck)
	handle("PUT /api/v1/system/updates/source", s.handleUpdateSource)
	handle("POST /api/v1/system/updates/download", s.handleUpdateDownload)
	handle("POST /api/v1/system/updates/upload", s.handleUpdateUpload)
	handle("POST /api/v1/system/updates/install", s.handleUpdateInstall)
	handle("POST /api/v1/system/updates/agents", s.handleQueueAgentUpdates)
	handle("DELETE /api/v1/system/updates/agents/{id}", s.handleCancelAgentUpdate)
}

// startUpdaterUnit hands over to a separate unit, which outlives this process.
func startUpdaterUnit(ctx context.Context, unit string) error {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "systemctl", "--user", "start", "--no-block", unit).CombinedOutput()
	if err != nil {
		return errors.New(strings.TrimSpace(string(out)) + " " + err.Error())
	}
	return nil
}

func (s *Server) auditUpdate(r *http.Request, action, outcome, deviceID string, details map[string]any) {
	u := userFromCtx(r)
	e := audit.Entry{
		ActorUserID: &u.ID, ActorEmail: u.Email, ActorType: "user", Action: action,
		ResourceType: "system", ResourceID: "updates", Outcome: outcome,
		IPAddress: audit.ClientIP(r), UserAgent: r.UserAgent(), Details: details,
	}
	if deviceID != "" {
		e.DeviceID, e.ResourceType, e.ResourceID = &deviceID, "device", deviceID
	}
	s.audit.Record(context.WithoutCancel(r.Context()), e)
}

func (s *Server) confirmPassword(w http.ResponseWriter, r *http.Request, password string) bool {
	u := userFromCtx(r)
	_, hash, err := s.store.GetUserByEmail(r.Context(), u.Email)
	if err != nil || !s.passwordAttempt(u.ID, func() bool { return auth.VerifyPassword(password, hash) }) {
		s.auditUpdate(r, "system.update.denied", "denied", "", map[string]any{"reason": "password"})
		writeError(w, http.StatusForbidden, "password_required", "Wrong password, or too many attempts. Wait a few minutes.")
		return false
	}
	return true
}

type agentRow struct {
	DeviceID  string `json:"device_id"`
	Name      string `json:"name"`
	Platform  string `json:"platform"`
	Version   string `json:"version"`
	Online    bool   `json:"online"`
	Outdated  bool   `json:"outdated"`
	CanUpdate bool   `json:"can_update"`
	Reason    string `json:"reason,omitempty"`
	Target    string `json:"target_version,omitempty"`
	State     string `json:"state,omitempty"` // queued, updating, succeeded, failed
	Message   string `json:"message,omitempty"`
}

// agentRows describes every enrolled device against the published agent release.
func (s *Server) agentRows(ctx context.Context) ([]agentRow, releases.Release, error) {
	rel, _ := releases.Load(s.cfg.ReleaseDir)
	devices, err := s.store.ListDevices(ctx)
	if err != nil {
		return nil, rel, err
	}
	queue, err := s.store.QueuedUpdates(ctx)
	if err != nil {
		return nil, rel, err
	}
	rows := []agentRow{}
	for _, d := range devices {
		if d.IsDemo || d.AgentVersion == "" {
			continue
		}
		row := agentRow{
			DeviceID: d.ID, Name: d.Name, Platform: d.OS + "-" + d.Arch, Version: d.AgentVersion,
			Online: s.hub.IsAgentConnected(d.ID), Outdated: releases.Newer(rel.Version, d.AgentVersion),
		}
		// An offline device keeps the capabilities it last reported.
		switch {
		case !slices.Contains(d.Capabilities.Actions, updateAction):
			row.Reason = "Self-update is not enabled on this device"
		case rel.Version != "" && !slices.Contains(rel.Platforms(), row.Platform):
			row.Reason = "The release has no build for this platform"
		default:
			row.CanUpdate = row.Outdated
		}
		if q, ok := queue[d.ID]; ok {
			row.Target, row.State, row.Message = q.TargetVersion, "queued", q.ActionMessage
			switch {
			case d.AgentVersion == q.TargetVersion || releases.Newer(d.AgentVersion, q.TargetVersion):
				row.State = "succeeded"
			case q.ActionStatus == "dispatched" || q.ActionStatus == "queued":
				row.State = "updating"
			case q.ActionStatus != "":
				row.State = "failed"
			}
		}
		rows = append(rows, row)
	}
	return rows, rel, nil
}

func (s *Server) handleUpdateOverview(w http.ResponseWriter, r *http.Request) {
	rows, rel, err := s.agentRows(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to load devices")
		return
	}
	pub, keyErr := selfupdate.LoadPublicKey(s.cfg.UpdateKeyPath)
	reason := ""
	switch {
	case s.cfg.UpdaterUnit == "":
		reason = "This server was not installed with the updater. Run the installer of this release once."
	case keyErr != nil:
		reason = keyErr.Error()
	}
	staged := []selfupdate.Manifest{}
	if keyErr == nil {
		for _, m := range selfupdate.ListStaged(s.cfg.UpdatesDir, pub) {
			if releases.Newer(m.Version, s.cfg.Version) {
				staged = append(staged, m)
			}
		}
	}
	src := selfupdate.ReadSource(s.cfg.UpdatesDir)
	status := selfupdate.ReadStatus(s.cfg.UpdatesDir)
	writeJSON(w, http.StatusOK, map[string]any{
		"server": map[string]any{
			"version": s.cfg.Version, "installable": reason == "", "reason": reason,
			"status": status, "busy": status.Busy(), "downloaded": staged,
			"source":       map[string]any{"repo": src.Repo, "has_token": src.Token != ""},
			"auto_install": s.autoInstall(),
		},
		"agents": map[string]any{"release_version": rel.Version, "devices": rows},
	})
}

func (s *Server) github() selfupdate.GitHub {
	return selfupdate.GitHub{API: s.cfg.GitHubAPI, Source: selfupdate.ReadSource(s.cfg.UpdatesDir)}
}

func (s *Server) handleUpdateCheck(w http.ResponseWriter, r *http.Request) {
	list, err := s.github().List(r.Context())
	if err != nil {
		writeError(w, http.StatusBadGateway, "check_failed", err.Error())
		return
	}
	newer := slices.DeleteFunc(list, func(a selfupdate.Available) bool { return !releases.Newer(a.Version, s.cfg.Version) })
	writeJSON(w, http.StatusOK, map[string]any{"releases": newer})
}

func (s *Server) handleUpdateSource(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Repo     string `json:"repo"`
		Token    string `json:"token"`
		Password string `json:"password"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_body", "Invalid JSON payload")
		return
	}
	if !s.confirmPassword(w, r, req.Password) {
		return
	}
	src := selfupdate.Source{Repo: strings.TrimSpace(req.Repo), Token: strings.TrimSpace(req.Token)}
	// Keep the stored token when only the form was saved again.
	if old := selfupdate.ReadSource(s.cfg.UpdatesDir); src.Token == "" && old.Repo == src.Repo {
		src.Token = old.Token
	}
	if err := selfupdate.SaveSource(s.cfg.UpdatesDir, src); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_source", err.Error())
		return
	}
	s.auditUpdate(r, "system.update.source", "success", "", map[string]any{"repo": src.Repo, "token_set": src.Token != ""})
	writeJSON(w, http.StatusOK, map[string]any{"repo": src.Repo, "has_token": src.Token != ""})
}

func (s *Server) handleUpdateDownload(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Version string `json:"version"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_body", "Invalid JSON payload")
		return
	}
	pub, err := selfupdate.LoadPublicKey(s.cfg.UpdateKeyPath)
	if err != nil {
		writeError(w, http.StatusConflict, "no_release_key", err.Error())
		return
	}
	st, err := s.github().Download(r.Context(), s.cfg.UpdatesDir, pub, req.Version)
	if err != nil {
		writeError(w, http.StatusBadGateway, "download_failed", err.Error())
		return
	}
	s.auditUpdate(r, "system.update.downloaded", "success", "", map[string]any{"version": st.Manifest.Version})
	writeJSON(w, http.StatusOK, st)
}

// handleUpdateUpload takes the two release files, descriptor first. The
// signature decides whether anything is kept.
func (s *Server) handleUpdateUpload(w http.ResponseWriter, r *http.Request) {
	pub, err := selfupdate.LoadPublicKey(s.cfg.UpdateKeyPath)
	if err != nil {
		writeError(w, http.StatusConflict, "no_release_key", err.Error())
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 600<<20)
	mr, err := r.MultipartReader()
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_body", "Expected a multipart upload")
		return
	}
	var desc []byte
	for {
		part, err := mr.NextPart()
		if err != nil {
			break
		}
		switch part.FormName() {
		case "release":
			desc, _ = io.ReadAll(io.LimitReader(part, 1<<20))
		case "bundle":
			if desc == nil {
				writeError(w, http.StatusBadRequest, "invalid_body", "Send the .release.json file before the bundle")
				return
			}
			st, err := selfupdate.Stage(s.cfg.UpdatesDir, pub, desc, part, "upload")
			if err != nil {
				// Read the rest, or the browser sees a broken connection
				// instead of the reason.
				_, _ = io.Copy(io.Discard, r.Body)
				s.auditUpdate(r, "system.update.uploaded", "denied", "", map[string]any{"error": err.Error()})
				writeError(w, http.StatusUnprocessableEntity, "invalid_release", err.Error())
				return
			}
			s.auditUpdate(r, "system.update.uploaded", "success", "", map[string]any{"version": st.Manifest.Version})
			writeJSON(w, http.StatusOK, st)
			return
		}
	}
	writeError(w, http.StatusBadRequest, "invalid_body", "Both the .release.json file and the bundle are required")
}

func (s *Server) handleUpdateInstall(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Version      string `json:"version"`
		Password     string `json:"password"`
		Confirm      bool   `json:"confirm"`
		UpdateAgents bool   `json:"update_agents"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_body", "Invalid JSON payload")
		return
	}
	if !req.Confirm {
		writeError(w, http.StatusBadRequest, "confirmation_required", "This action requires explicit confirmation (confirm=true)")
		return
	}
	if !s.confirmPassword(w, r, req.Password) {
		return
	}
	u := userFromCtx(r)
	from := s.cfg.Version
	version, fail := s.installRelease(r.Context(), req.Version, req.UpdateAgents, &u.ID, u.Email)
	if fail != nil {
		writeError(w, fail.status, fail.code, fail.message)
		return
	}
	s.auditUpdate(r, "system.update.install", "success", "", map[string]any{"from_version": from, "to_version": version, "update_agents": req.UpdateAgents})
	writeJSON(w, http.StatusAccepted, map[string]any{"status": selfupdate.ReadStatus(s.cfg.UpdatesDir)})
}

type installError struct {
	status        int
	code, message string
}

// installRelease hands a verified, newer release to the updater, which checks
// health and rolls back by itself. Both the dashboard and automatic
// deployments go through here.
func (s *Server) installRelease(ctx context.Context, want string, updateAgents bool, userID *string, email string) (string, *installError) {
	pub, err := selfupdate.LoadPublicKey(s.cfg.UpdateKeyPath)
	if err != nil || s.cfg.UpdaterUnit == "" {
		return "", &installError{http.StatusConflict, "not_installable", "This server has no updater set up. Run the installer of the release once."}
	}
	s.updateMu.Lock()
	defer s.updateMu.Unlock()
	if selfupdate.ReadStatus(s.cfg.UpdatesDir).Busy() {
		return "", &installError{http.StatusConflict, "update_in_progress", "A server update is already running"}
	}
	m, _, err := selfupdate.OpenStaged(s.cfg.UpdatesDir, want, pub)
	if err != nil {
		return "", &installError{http.StatusUnprocessableEntity, "invalid_release", err.Error()}
	}
	// Refuses replaying an older signed release.
	if !releases.Newer(m.Version, s.cfg.Version) {
		return "", &installError{http.StatusConflict, "not_newer", "Only newer versions can be installed"}
	}
	if updateAgents {
		// Queued now, sent once the new release is being served. If the server
		// rolls back, the release never appears and nothing is sent.
		rows, _, err := s.agentRows(ctx)
		if err != nil {
			return "", &installError{http.StatusInternalServerError, "internal_error", "Failed to load devices"}
		}
		for _, row := range rows {
			if releases.Newer(m.Version, row.Version) && row.Reason == "" {
				_ = s.store.EnqueueUpdate(ctx, store.QueuedUpdate{DeviceID: row.DeviceID, TargetVersion: m.Version, UserID: userID, Email: email})
			}
		}
	}
	if err := selfupdate.Request(s.cfg.UpdatesDir, s.cfg.Version, m.Version); err != nil {
		return "", &installError{http.StatusInternalServerError, "internal_error", "Failed to record the update request"}
	}
	if err := s.startUpdater(ctx, s.cfg.UpdaterUnit); err != nil {
		selfupdate.Abort(s.cfg.UpdatesDir, "Could not start the updater: "+err.Error())
		return "", &installError{http.StatusInternalServerError, "updater_failed", "Could not start the updater"}
	}
	return m.Version, nil
}

func (s *Server) handleQueueAgentUpdates(w http.ResponseWriter, r *http.Request) {
	var req struct {
		DeviceIDs []string `json:"device_ids"`
		Confirm   bool     `json:"confirm"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_body", "Invalid JSON payload")
		return
	}
	if !req.Confirm {
		writeError(w, http.StatusBadRequest, "confirmation_required", "This action requires explicit confirmation (confirm=true)")
		return
	}
	rows, rel, err := s.agentRows(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to load devices")
		return
	}
	u := userFromCtx(r)
	queued := []string{}
	for _, row := range rows {
		if !row.CanUpdate || (len(req.DeviceIDs) > 0 && !slices.Contains(req.DeviceIDs, row.DeviceID)) || row.State == "updating" {
			continue
		}
		if err := s.store.EnqueueUpdate(r.Context(), store.QueuedUpdate{DeviceID: row.DeviceID, TargetVersion: rel.Version, UserID: &u.ID, Email: u.Email}); err != nil {
			writeError(w, http.StatusInternalServerError, "internal_error", "Failed to queue the update")
			return
		}
		queued = append(queued, row.DeviceID)
		s.auditUpdate(r, "device.update.queued", "success", row.DeviceID, map[string]any{"from_version": row.Version, "to_version": rel.Version})
		if dev, err := s.store.GetDevice(r.Context(), row.DeviceID); err == nil {
			s.dispatchQueuedUpdate(context.WithoutCancel(r.Context()), dev)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"queued": queued})
}

func (s *Server) handleCancelAgentUpdate(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	s.queueMu.Lock()
	defer s.queueMu.Unlock()
	q, ok, err := s.store.QueuedUpdate(r.Context(), id)
	if err != nil || !ok {
		writeError(w, http.StatusNotFound, "not_found", "No update is queued for this device")
		return
	}
	if q.ActionStatus == "dispatched" {
		writeError(w, http.StatusConflict, "update_in_progress", "The device is already installing this update")
		return
	}
	if err := s.store.RemoveQueuedUpdate(r.Context(), id); err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to remove the update")
		return
	}
	s.auditUpdate(r, "device.update.cancelled", "success", id, map[string]any{"to_version": q.TargetVersion})
	w.WriteHeader(http.StatusNoContent)
}

// dispatchQueuedUpdate sends a waiting update to a device that just showed up.
// The agent still verifies the signature with its own key.
func (s *Server) dispatchQueuedUpdate(ctx context.Context, dev model.Device) {
	s.queueMu.Lock()
	defer s.queueMu.Unlock()
	q, ok, err := s.store.QueuedUpdate(ctx, dev.ID)
	if err != nil || !ok || q.ActionID != "" || !s.hub.IsAgentConnected(dev.ID) || !slices.Contains(dev.Capabilities.Actions, updateAction) {
		return
	}
	// A queued update waits until CI jobs on the device are done.
	if ci := dev.Capabilities.CI; ci != nil && len(ci.Running) > 0 {
		return
	}
	rel, ok := releases.Load(s.cfg.ReleaseDir)
	if !ok || rel.Version != q.TargetVersion || !releases.Newer(rel.Version, dev.AgentVersion) || !slices.Contains(rel.Platforms(), dev.OS+"-"+dev.Arch) {
		return
	}
	if busy, err := s.store.HasInFlightAction(ctx, dev.ID, updateAction); err != nil || busy {
		return
	}
	action, err := s.store.CreateDeviceAction(ctx, model.DeviceAction{
		DeviceID: dev.ID, ActionType: updateAction, RequestedByUserID: q.UserID, RequestedByEmail: q.Email,
		Status: "dispatched", Message: "Sent to the device",
	})
	if err != nil {
		s.logger.Warn("cannot record agent update", "device_id", dev.ID, "error", err)
		return
	}
	if err := s.store.SetQueuedAction(ctx, dev.ID, action.ID); err != nil {
		s.logger.Warn("cannot link agent update", "device_id", dev.ID, "error", err)
	}
	s.hub.Broadcast("action.updated", action)
	s.audit.Record(ctx, audit.Entry{
		ActorUserID: q.UserID, ActorEmail: q.Email, ActorType: "system", DeviceID: &dev.ID,
		Action: "device.action." + updateAction, ResourceType: "device_action", ResourceID: action.ID, Outcome: "success",
		Details: map[string]any{"from_version": dev.AgentVersion, "to_version": rel.Version, "queued": true},
	})
	if err := s.hub.SendToAgent(ctx, dev.ID, map[string]any{
		"type": "action_request", "id": action.ID, "timestamp": time.Now().UTC(),
		"payload": map[string]any{"action_id": action.ID, "action_type": updateAction, "params": json.RawMessage(`{}`)},
	}); err != nil {
		if done, err := s.store.CompleteDeviceAction(ctx, action.ID, "failed", err.Error(), nil); err == nil {
			s.hub.Broadcast("action.updated", done)
		}
	}
}

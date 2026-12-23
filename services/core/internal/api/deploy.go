package api

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/vctr/compute-hub/services/core/internal/audit"
	"github.com/vctr/compute-hub/services/core/internal/releases"
	"github.com/vctr/compute-hub/services/core/internal/selfupdate"
)

// Automatic deployment is off unless an admin turns it on. It installs only
// releases signed with the key this server already trusts, never while CI jobs
// run, and never a version that was rolled back before.

const deployInterval = 30 * time.Minute

type deployPolicy struct {
	AutoInstall bool `json:"auto_install"`
}

func (s *Server) policyPath() string { return filepath.Join(s.cfg.UpdatesDir, "policy.json") }

func (s *Server) autoInstall() bool {
	var p deployPolicy
	if b, err := os.ReadFile(s.policyPath()); err == nil {
		_ = json.Unmarshal(b, &p)
	}
	return p.AutoInstall
}

func (s *Server) handleUpdatePolicy(w http.ResponseWriter, r *http.Request) {
	var req struct {
		AutoInstall bool   `json:"auto_install"`
		Password    string `json:"password"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_body", "Invalid JSON payload")
		return
	}
	if !s.confirmPassword(w, r, req.Password) {
		return
	}
	b, _ := json.Marshal(deployPolicy{AutoInstall: req.AutoInstall})
	err := os.MkdirAll(s.cfg.UpdatesDir, 0o700)
	if err == nil {
		err = os.WriteFile(s.policyPath(), b, 0o600)
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to save the setting")
		return
	}
	s.auditUpdate(r, "system.update.policy", "success", "", map[string]any{"auto_install": req.AutoInstall})
	writeJSON(w, http.StatusOK, map[string]any{"auto_install": req.AutoInstall})
}

func (s *Server) runDeployments(ctx context.Context) {
	t := time.NewTicker(deployInterval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.deployNewest(ctx)
		}
	}
}

// deployNewest installs the newest published release, if the policy allows.
func (s *Server) deployNewest(ctx context.Context) {
	if !s.autoInstall() || s.cfg.UpdaterUnit == "" {
		return
	}
	status := selfupdate.ReadStatus(s.cfg.UpdatesDir)
	if status.Busy() {
		return
	}
	// A restart would cut running CI jobs off from their logs; wait for them.
	if runners, err := s.store.CIRunners(ctx, 0); err != nil || len(runners) > 0 {
		return
	}
	pub, err := selfupdate.LoadPublicKey(s.cfg.UpdateKeyPath)
	if err != nil {
		return
	}
	list, err := s.github().List(ctx)
	if err != nil {
		s.logger.Warn("automatic deployment: check failed", "error", err)
		return
	}
	newest := ""
	for _, a := range list {
		if releases.Newer(a.Version, s.cfg.Version) && (newest == "" || releases.Newer(a.Version, newest)) {
			newest = a.Version
		}
	}
	failedBefore := status.To == newest && (status.State == selfupdate.StateRolledBack || status.State == selfupdate.StateFailed)
	if newest == "" || failedBefore {
		return
	}
	if _, err := s.github().Download(ctx, s.cfg.UpdatesDir, pub, newest); err != nil {
		s.logger.Warn("automatic deployment: download failed", "version", newest, "error", err)
		return
	}
	outcome, details := "success", map[string]any{"from_version": s.cfg.Version, "to_version": newest}
	if _, fail := s.installRelease(ctx, newest, true, nil, "auto-deploy"); fail != nil {
		outcome, details["error"] = "failure", fail.message
	}
	s.audit.Record(ctx, audit.Entry{ActorType: "system", ActorEmail: "auto-deploy", Action: "system.update.install",
		ResourceType: "system", ResourceID: "updates", Outcome: outcome, Details: details})
}

package api

import (
	"context"
	"encoding/base64"
	"net/http"
	"strings"

	"github.com/vctr/compute-hub/services/core/internal/auth"
	"github.com/vctr/compute-hub/services/core/internal/model"
	"github.com/vctr/compute-hub/services/core/internal/releases"
)

func (s *Server) handleAgentReleaseInfo(w http.ResponseWriter, _ *http.Request) {
	rel, ok := releases.Load(s.cfg.ReleaseDir)
	if !ok {
		writeJSON(w, http.StatusOK, map[string]any{"available": false, "version": "", "platforms": []string{}})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"available": true, "version": rel.Version, "platforms": rel.Platforms()})
}

// requireAgent admits only requests carrying an enrolled, unrevoked agent token.
func (s *Server) requireAgent(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		token, found := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if found && strings.TrimSpace(token) != "" {
			if dev, err := s.store.GetDeviceByAgentTokenHash(r.Context(), auth.HashToken(strings.TrimSpace(token))); err == nil {
				next(w, r.WithContext(context.WithValue(r.Context(), agentCtxKey, dev)))
				return
			}
		}
		writeError(w, http.StatusUnauthorized, "invalid_agent_token", "Invalid or revoked agent token")
	}
}

// requireAnyAgent also admits the workload account of a device: it runs the same
// program and gets its updates from the same place.
func (s *Server) requireAnyAgent(next http.HandlerFunc) http.HandlerFunc {
	management := s.requireAgent(next)
	return func(w http.ResponseWriter, r *http.Request) {
		if _, ok := s.workloadAgent(r); ok {
			next(w, r)
			return
		}
		management(w, r)
	}
}

func (s *Server) handleAgentReleaseManifest(w http.ResponseWriter, _ *http.Request) {
	rel, ok := releases.Load(s.cfg.ReleaseDir)
	if !ok {
		writeError(w, http.StatusNotFound, "no_release", "No agent release is published")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"manifest":  base64.StdEncoding.EncodeToString(rel.Manifest),
		"signature": rel.Signature,
	})
}

func (s *Server) handleAgentReleaseFile(w http.ResponseWriter, r *http.Request) {
	rel, ok := releases.Load(s.cfg.ReleaseDir)
	if ok {
		if path, listed := rel.File(s.cfg.ReleaseDir, r.PathValue("platform"), r.PathValue("name")); listed {
			w.Header().Set("Content-Type", "application/octet-stream")
			http.ServeFile(w, r, path)
			return
		}
	}
	writeError(w, http.StatusNotFound, "not_found", "No such release file")
}

const agentCtxKey ctxKey = "auth_agent"

func agentFromCtx(r *http.Request) model.Device {
	d, _ := r.Context().Value(agentCtxKey).(model.Device)
	return d
}

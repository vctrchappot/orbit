package api

import (
	"encoding/base64"
	"net/http"
	"strings"

	"github.com/vctr/compute-hub/services/core/internal/installers"
	"github.com/vctr/compute-hub/services/core/internal/releases"
	"github.com/vctr/compute-hub/services/core/internal/selfupdate"
)

// handleInstallScript is public: the script holds no secret and does nothing
// without an enrollment token.
func (s *Server) handleInstallScript(w http.ResponseWriter, r *http.Request) {
	key := ""
	if pub, err := selfupdate.LoadPublicKey(s.cfg.UpdateKeyPath); err == nil {
		key = base64.StdEncoding.EncodeToString(pub)
	}
	script, ok := installers.Script(r.PathValue("os"), key)
	if !ok {
		writeError(w, http.StatusNotFound, "not_found", "No installer for this system")
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	_, _ = w.Write([]byte(script))
}

// handleInstallFile hands the agent binary to a device that is about to enroll.
// The enrollment token is checked, not consumed.
func (s *Server) handleInstallFile(w http.ResponseWriter, r *http.Request) {
	token, found := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !found {
		writeError(w, http.StatusUnauthorized, "missing_token", "Enrollment token is required")
		return
	}
	valid, err := s.store.EnrollmentTokenUsable(r.Context(), token)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Could not check the token")
		return
	}
	if !valid {
		writeError(w, http.StatusUnauthorized, "invalid_token", "Enrollment token is invalid, expired, or already used")
		return
	}
	rel, ok := releases.Load(s.cfg.ReleaseDir)
	if ok {
		if path, listed := rel.File(s.cfg.ReleaseDir, r.PathValue("platform"), r.PathValue("name")); listed {
			w.Header().Set("Content-Type", "application/octet-stream")
			http.ServeFile(w, r, path)
			return
		}
	}
	writeError(w, http.StatusNotFound, "not_found", "No agent is published for this platform")
}

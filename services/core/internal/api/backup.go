package api

import (
	"context"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/vctr/compute-hub/services/core/internal/audit"
	"github.com/vctr/compute-hub/services/core/internal/auth"
	"github.com/vctr/compute-hub/services/core/internal/backup"
)

// handleBackupDownload hands an admin a copy of the database. It holds password
// and token hashes, so it needs the browser session and the password again.
func (s *Server) handleBackupDownload(w http.ResponseWriter, r *http.Request) {
	u := userFromCtx(r)
	var req struct {
		Password string `json:"password"`
	}
	_ = decodeJSON(r, &req)
	_, hash, err := s.store.GetUserByEmail(r.Context(), u.Email)
	record := func(outcome string) {
		s.audit.Record(context.WithoutCancel(r.Context()), audit.Entry{
			ActorUserID: &u.ID, ActorEmail: u.Email, ActorType: "user", Action: "system.backup.downloaded",
			ResourceType: "system", Outcome: outcome, IPAddress: audit.ClientIP(r), UserAgent: r.UserAgent(),
		})
	}
	if err != nil || !s.passwordAttempt(u.ID, func() bool { return auth.VerifyPassword(req.Password, hash) }) {
		record("denied")
		writeError(w, http.StatusForbidden, "password_required", "Wrong password, or too many attempts. Wait a few minutes.")
		return
	}
	dir, err := os.MkdirTemp("", "orbit-backup-*")
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to prepare the backup")
		return
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "orbit.db")
	if err := backup.Create(r.Context(), s.cfg.DBPath, path); err != nil {
		s.logger.Error("backup failed", "error", err)
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to create the backup")
		return
	}
	f, err := os.Open(path)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to read the backup")
		return
	}
	defer f.Close()
	record("success")
	w.Header().Set("Content-Type", "application/vnd.sqlite3")
	w.Header().Set("Content-Disposition", `attachment; filename="orbit-`+time.Now().Format("2006-01-02")+`.db"`)
	w.Header().Set("Cache-Control", "no-store")
	if st, err := f.Stat(); err == nil {
		w.Header().Set("Content-Length", strconv.FormatInt(st.Size(), 10))
	}
	_, _ = io.Copy(w, f)
}

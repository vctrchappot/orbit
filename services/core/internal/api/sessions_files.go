package api

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/coder/websocket"
	"github.com/vctr/compute-hub/services/core/internal/audit"
	"github.com/vctr/compute-hub/services/core/internal/auth"
	"github.com/vctr/compute-hub/services/core/internal/hub"
	"github.com/vctr/compute-hub/services/core/internal/model"
	"github.com/vctr/compute-hub/services/core/internal/sessions"
	"github.com/vctr/compute-hub/services/core/internal/store"
	"golang.org/x/crypto/ssh"
)

const maxFileUploadBytes = 5 << 20 // 5 MiB

type pendingSSHTicket struct {
	UserID    string
	DeviceID  string
	Host      string
	Port      int
	Username  string
	Signer    ssh.Signer
	AcceptKey string // the new host key the person decided to trust
	Cols      int
	Rows      int
	ExpiresAt time.Time
}

// ---------- Remote Desktop Launchers ----------

func (s *Server) handleRemoteDesktop(w http.ResponseWriter, r *http.Request) {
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
	writeJSON(w, http.StatusOK, map[string]any{
		"device_id": dev.ID,
		"launchers": sessions.BuildRemoteDesktopLaunchers(dev),
	})
}

// ---------- Interactive Sessions ----------

func (s *Server) handleListSessions(w http.ResponseWriter, r *http.Request) {
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	items, err := s.store.ListRemoteSessions(r.Context(), r.URL.Query().Get("device_id"), limit)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to list sessions")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"sessions":       items,
		"active_ssh":     s.sessions.ActiveCount(),
		"server_key_set": s.cfg.SSHKeyPath != "",
		"idle_timeout_s": int(s.cfg.SessionIdleTTL.Seconds()),
		"max_duration_s": int(s.cfg.SessionMaxTTL.Seconds()),
	})
}

func (s *Server) handleCreateSession(w http.ResponseWriter, r *http.Request) {
	u := userFromCtx(r)
	deviceID := r.PathValue("id")
	dev, err := s.store.GetDevice(r.Context(), deviceID)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "not_found", "Device not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to load device")
		return
	}
	if dev.IsDemo {
		writeError(w, http.StatusUnprocessableEntity, "demo_device", "Interactive sessions are disabled for demo devices.")
		return
	}

	var req struct {
		Kind          string `json:"kind"` // "ssh" | "rdp" | "vnc" | "moonlight"
		TargetHost    string `json:"target_host"`
		TargetPort    int    `json:"target_port"`
		SSHUsername   string `json:"ssh_username"`
		PrivateKeyPEM string `json:"private_key_pem"`
		Passphrase    string `json:"passphrase"`
		Password      string `json:"password"`        // for the server's own key
		AcceptHostKey string `json:"accept_host_key"` // after the device's key changed
		Cols          int    `json:"cols"`
		Rows          int    `json:"rows"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_body", "Invalid JSON payload")
		return
	}
	kind := strings.ToLower(strings.TrimSpace(req.Kind))
	if kind == "" {
		kind = "ssh"
	}
	if !slices.Contains([]string{"ssh", "rdp", "vnc", "moonlight"}, kind) {
		writeError(w, http.StatusBadRequest, "invalid_kind", "Session kind must be ssh, rdp, vnc, or moonlight")
		return
	}

	perm := model.PermRemoteDesktop
	if kind == "ssh" {
		perm = model.PermSSH
	}
	if !s.allowed(w, r, u, dev.ID, perm) {
		return
	}

	host := strings.TrimSpace(req.TargetHost)
	if host == "" {
		host = dev.TailnetAddress()
	}
	if host == "" {
		host = dev.LANAddress()
	}
	ip, err := sessions.ValidatePrivateHost(host)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_host", err.Error())
		return
	}
	// The rules are per device, so the address must be one of this device, and
	// the rules of every other device that has it count too.
	if !dev.HasAddress(ip) {
		writeError(w, http.StatusBadRequest, "invalid_host", "This is not an address of "+dev.Name+". Enter it in the device's settings first.")
		return
	}
	all, err := s.store.ListDevices(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to load the devices")
		return
	}
	for _, other := range all {
		if other.ID != dev.ID && other.HasAddress(ip) && !s.allowed(w, r, u, other.ID, perm) {
			return
		}
	}
	host = ip.String()

	port := req.TargetPort
	if port <= 0 {
		switch kind {
		case "ssh":
			port = 22
		case "rdp":
			port = 3389
		case "vnc":
			port = 5900
		case "moonlight":
			port = 47984
		}
	}
	if port < 1 || port > 65535 {
		writeError(w, http.StatusBadRequest, "invalid_port", "Target port must be between 1 and 65535")
		return
	}

	// Non-SSH launchers are client-side deep links; record an audited launch event.
	if kind != "ssh" {
		now := time.Now().UTC()
		zero := int64(0)
		rs, err := s.store.CreateRemoteSession(r.Context(), model.RemoteSession{
			DeviceID:        dev.ID,
			UserID:          &u.ID,
			UserEmail:       u.Email,
			Kind:            kind,
			TargetHost:      host,
			TargetPort:      port,
			Status:          "closed",
			StartedAt:       now,
			EndedAt:         &now,
			DurationSeconds: &zero,
		})
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal_error", "Failed to record session launch")
			return
		}
		s.hub.Broadcast("session.updated", rs)
		s.audit.Record(r.Context(), audit.Entry{
			ActorUserID:  &u.ID,
			ActorEmail:   u.Email,
			ActorType:    "user",
			DeviceID:     &dev.ID,
			Action:       "session.launch." + kind,
			ResourceType: "remote_session",
			ResourceID:   rs.ID,
			Outcome:      "success",
			IPAddress:    audit.ClientIP(r),
			UserAgent:    r.UserAgent(),
			Details:      map[string]any{"host": host, "port": port},
		})
		writeJSON(w, http.StatusCreated, map[string]any{"session": rs})
		return
	}

	username := strings.TrimSpace(req.SSHUsername)
	if username == "" {
		writeError(w, http.StatusBadRequest, "missing_username", "ssh_username is required")
		return
	}
	if strings.TrimSpace(req.PrivateKeyPEM) == "" && s.cfg.SSHKeyPath != "" {
		if u.Role != model.RoleAdmin {
			writeError(w, http.StatusForbidden, "forbidden", "Only an administrator can use the server's key. Use your own.")
			return
		}
		if !s.confirmPassword(w, r, req.Password) {
			return
		}
	}
	signer, err := sessions.ParseSigner(req.PrivateKeyPEM, req.Passphrase, s.cfg.SSHKeyPath)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_ssh_key", err.Error())
		return
	}

	rs, err := s.store.CreateRemoteSession(r.Context(), model.RemoteSession{
		DeviceID:    dev.ID,
		UserID:      &u.ID,
		UserEmail:   u.Email,
		Kind:        "ssh",
		TargetHost:  host,
		TargetPort:  port,
		SSHUsername: username,
		Status:      "pending",
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to create session record")
		return
	}

	s.putSSHTicket(rs.ID, pendingSSHTicket{
		UserID:    u.ID,
		DeviceID:  dev.ID,
		Host:      host,
		Port:      port,
		Username:  username,
		Signer:    signer,
		AcceptKey: strings.TrimSpace(req.AcceptHostKey),
		Cols:      req.Cols,
		Rows:      req.Rows,
		ExpiresAt: time.Now().Add(60 * time.Second),
	})

	s.hub.Broadcast("session.updated", rs)
	s.audit.Record(r.Context(), audit.Entry{
		ActorUserID:  &u.ID,
		ActorEmail:   u.Email,
		ActorType:    "user",
		DeviceID:     &dev.ID,
		Action:       "session.ssh.created",
		ResourceType: "remote_session",
		ResourceID:   rs.ID,
		Outcome:      "success",
		IPAddress:    audit.ClientIP(r),
		UserAgent:    r.UserAgent(),
		Details:      map[string]any{"host": host, "port": port, "username": username},
	})

	writeJSON(w, http.StatusCreated, map[string]any{
		"session": rs,
		"ws_path": "/api/v1/sessions/" + rs.ID + "/ws",
	})
}

func (s *Server) handleSessionWS(w http.ResponseWriter, r *http.Request) {
	if !auth.IsOriginAllowed(r, s.cfg.AllowedOrigins) {
		writeError(w, http.StatusForbidden, "origin_forbidden", "Origin not allowed")
		return
	}
	u := userFromCtx(r)
	sessionID := r.PathValue("id")
	ticket, ok := s.takeSSHTicket(sessionID)
	if !ok || ticket.UserID != u.ID || time.Now().After(ticket.ExpiresAt) {
		writeError(w, http.StatusUnauthorized, "invalid_ticket", "Session ticket is invalid, expired, or already used")
		return
	}

	if !s.allowed(w, r, u, ticket.DeviceID, model.PermSSH) {
		return
	}

	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		InsecureSkipVerify: true, // Origin validated above
	})
	if err != nil {
		return
	}
	defer conn.Close(websocket.StatusNormalClosure, "session ended")
	conn.SetReadLimit(256 << 10)

	sendFrame := func(ctx context.Context, v any) error {
		b, err := json.Marshal(v)
		if err != nil {
			return err
		}
		wctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		return conn.Write(wctx, websocket.MessageText, b)
	}

	changedKey := ""
	live, err := s.sessions.OpenSSH(r.Context(), sessions.OpenConfig{
		SessionID: sessionID,
		Host:      ticket.Host,
		Port:      ticket.Port,
		Username:  ticket.Username,
		Signer:    ticket.Signer,
		Cols:      ticket.Cols,
		Rows:      ticket.Rows,
		IdleTTL:   s.cfg.SessionIdleTTL,
		MaxTTL:    s.cfg.SessionMaxTTL,
		CheckHostKey: func(fingerprint string) error {
			trusted, err := s.store.TrustHostKey(r.Context(), ticket.DeviceID, net.JoinHostPort(ticket.Host, strconv.Itoa(ticket.Port)), fingerprint, ticket.AcceptKey)
			if err == nil && !trusted {
				changedKey = fingerprint
				err = errors.New("the device shows another host key than before: " + fingerprint + ". If you did not set it up again, somebody may be between you and the device")
			}
			return err
		},
	})
	if err != nil {
		failed, _ := s.store.UpdateRemoteSessionStatus(context.Background(), sessionID, "failed", err.Error())
		s.hub.Broadcast("session.updated", failed)
		s.audit.Record(context.Background(), audit.Entry{
			ActorUserID:  &u.ID,
			ActorEmail:   u.Email,
			ActorType:    "user",
			DeviceID:     &ticket.DeviceID,
			Action:       "session.ssh.failed",
			ResourceType: "remote_session",
			ResourceID:   sessionID,
			Outcome:      "failure",
			IPAddress:    audit.ClientIP(r),
			Details:      map[string]any{"host": ticket.Host, "error": err.Error()},
		})
		_ = sendFrame(r.Context(), map[string]any{"type": "error", "message": err.Error(), "changed_host_key": changedKey})
		return
	}
	defer func() {
		live.Close()
		s.sessions.Unregister(sessionID)
	}()

	activeRec, _ := s.store.UpdateRemoteSessionStatus(r.Context(), sessionID, "active", "")
	s.hub.Broadcast("session.updated", activeRec)
	s.audit.Record(r.Context(), audit.Entry{
		ActorUserID:  &u.ID,
		ActorEmail:   u.Email,
		ActorType:    "user",
		DeviceID:     &ticket.DeviceID,
		Action:       "session.ssh.opened",
		ResourceType: "remote_session",
		ResourceID:   sessionID,
		Outcome:      "success",
		IPAddress:    audit.ClientIP(r),
		Details:      map[string]any{"host": ticket.Host, "host_key_fp": live.HostKeyFP},
	})

	_ = sendFrame(r.Context(), map[string]any{
		"type":           "ready",
		"session_id":     sessionID,
		"host_key_fp":    live.HostKeyFP,
		"idle_timeout_s": int(s.cfg.SessionIdleTTL.Seconds()),
		"max_duration_s": int(s.cfg.SessionMaxTTL.Seconds()),
	})

	ctx, cancel := s.track(r, u, ticket.DeviceID, model.PermSSH, model.RoleOperator)
	defer cancel()

	// Pump stdout & stderr to WebSocket.
	pump := func(reader io.Reader) {
		buf := make([]byte, 8192)
		for {
			n, rerr := reader.Read(buf)
			if n > 0 {
				if err := sendFrame(ctx, map[string]any{
					"type":     "output",
					"data_b64": base64.StdEncoding.EncodeToString(buf[:n]),
				}); err != nil {
					cancel()
					return
				}
			}
			if rerr != nil {
				return
			}
		}
	}
	go func() {
		pump(live.Stdout())
		cancel()
	}()
	go pump(live.Stderr())

	// Pump WebSocket input/resize frames to SSH PTY.
	go func() {
		defer cancel()
		for {
			_, data, err := conn.Read(ctx)
			if err != nil {
				return
			}
			var msg struct {
				Type    string `json:"type"`
				DataB64 string `json:"data_b64"`
				Cols    int    `json:"cols"`
				Rows    int    `json:"rows"`
			}
			if err := json.Unmarshal(data, &msg); err != nil {
				continue
			}
			switch msg.Type {
			case "input":
				raw, err := base64.StdEncoding.DecodeString(msg.DataB64)
				if err == nil && len(raw) > 0 {
					if _, err := live.Write(raw); err != nil {
						return
					}
				}
			case "resize":
				_ = live.Resize(msg.Cols, msg.Rows)
			}
		}
	}()

	<-ctx.Done()
	live.Close()
	_ = live.Wait()

	// Preserve "terminated" if an admin already terminated the session.
	cur, err := s.store.GetRemoteSession(context.Background(), sessionID)
	if err == nil && cur.Status == "active" {
		closed, _ := s.store.UpdateRemoteSessionStatus(context.Background(), sessionID, "closed", "")
		s.hub.Broadcast("session.updated", closed)
		s.audit.Record(context.Background(), audit.Entry{
			ActorUserID:  &u.ID,
			ActorEmail:   u.Email,
			ActorType:    "user",
			DeviceID:     &ticket.DeviceID,
			Action:       "session.ssh.closed",
			ResourceType: "remote_session",
			ResourceID:   sessionID,
			Outcome:      "success",
		})
	}
	_ = sendFrame(context.Background(), map[string]any{"type": "closed", "reason": "session ended"})
}

func (s *Server) handleTerminateSession(w http.ResponseWriter, r *http.Request) {
	u := userFromCtx(r)
	sessionID := r.PathValue("id")
	rec, err := s.store.GetRemoteSession(r.Context(), sessionID)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "not_found", "Session not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to load session")
		return
	}
	// Operators may terminate their own sessions; admins may terminate any session.
	if u.Role != model.RoleAdmin && (rec.UserID == nil || *rec.UserID != u.ID) {
		writeError(w, http.StatusForbidden, "forbidden", "Only admins can terminate another user's session")
		return
	}
	s.takeSSHTicket(sessionID)
	s.sessions.Terminate(sessionID)
	updated, err := s.store.UpdateRemoteSessionStatus(r.Context(), sessionID, "terminated", "Terminated by "+u.Email)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to update session")
		return
	}
	s.hub.Broadcast("session.updated", updated)
	s.audit.Record(r.Context(), audit.Entry{
		ActorUserID:  &u.ID,
		ActorEmail:   u.Email,
		ActorType:    "user",
		DeviceID:     &rec.DeviceID,
		Action:       "session.terminated",
		ResourceType: "remote_session",
		ResourceID:   sessionID,
		Outcome:      "success",
		IPAddress:    audit.ClientIP(r),
		UserAgent:    r.UserAgent(),
	})
	writeJSON(w, http.StatusOK, map[string]any{"session": updated})
}

func (s *Server) putSSHTicket(id string, t pendingSSHTicket) {
	s.ticketMu.Lock()
	defer s.ticketMu.Unlock()
	now := time.Now()
	for k, v := range s.sshTickets {
		if now.After(v.ExpiresAt) {
			delete(s.sshTickets, k)
		}
	}
	s.sshTickets[id] = t
}

func (s *Server) takeSSHTicket(id string) (pendingSSHTicket, bool) {
	s.ticketMu.Lock()
	defer s.ticketMu.Unlock()
	t, ok := s.sshTickets[id]
	delete(s.sshTickets, id)
	return t, ok
}

// ---------- Scoped File Browser ----------

func (s *Server) handleListFiles(w http.ResponseWriter, r *http.Request) {
	u := userFromCtx(r)
	deviceID := r.PathValue("id")
	dev, ok := s.requireFileDevice(w, r, deviceID)
	if !ok {
		return
	}
	rootID := strings.TrimSpace(r.URL.Query().Get("root"))
	if rootID == "" && len(dev.Capabilities.FileRoots) > 0 {
		rootID = dev.Capabilities.FileRoots[0].ID
	}
	relPath := r.URL.Query().Get("path")

	resp, err := s.hub.SendFileRequest(r.Context(), dev.ID, auth.GenerateID("fil"), model.FileRequestPayload{
		Op:      "list",
		RootID:  rootID,
		RelPath: relPath,
	}, 15*time.Second)
	if err != nil {
		writeFileHubError(w, err)
		return
	}
	if !resp.OK {
		writeError(w, fileErrorStatus(resp.ErrorCode), resp.ErrorCode, resp.Error)
		return
	}
	s.audit.Record(r.Context(), audit.Entry{
		ActorUserID:  &u.ID,
		ActorEmail:   u.Email,
		ActorType:    "user",
		DeviceID:     &dev.ID,
		Action:       "files.list",
		ResourceType: "device_files",
		ResourceID:   rootID + ":" + resp.RelPath,
		Outcome:      "success",
		IPAddress:    audit.ClientIP(r),
	})
	// The agent omits the list for an empty folder; clients expect an array.
	entries := resp.Entries
	if entries == nil {
		entries = []model.FileEntry{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"device_id":          dev.ID,
		"roots":              dev.Capabilities.FileRoots,
		"file_write_enabled": dev.Capabilities.FileWriteEnabled,
		"root_id":            resp.RootID,
		"rel_path":           resp.RelPath,
		"entries":            entries,
		"truncated":          resp.Truncated,
	})
}

func (s *Server) handleReadFile(w http.ResponseWriter, r *http.Request) {
	u := userFromCtx(r)
	deviceID := r.PathValue("id")
	dev, ok := s.requireFileDevice(w, r, deviceID)
	if !ok {
		return
	}
	rootID := strings.TrimSpace(r.URL.Query().Get("root"))
	relPath := strings.TrimSpace(r.URL.Query().Get("path"))
	if rootID == "" || relPath == "" {
		writeError(w, http.StatusBadRequest, "missing_params", "root and path query parameters are required")
		return
	}

	resp, err := s.hub.SendFileRequest(r.Context(), dev.ID, auth.GenerateID("fil"), model.FileRequestPayload{
		Op:      "read",
		RootID:  rootID,
		RelPath: relPath,
	}, 20*time.Second)
	if err != nil {
		writeFileHubError(w, err)
		return
	}
	if !resp.OK {
		writeError(w, fileErrorStatus(resp.ErrorCode), resp.ErrorCode, resp.Error)
		return
	}

	raw, err := base64.StdEncoding.DecodeString(resp.DataBase64)
	if err != nil {
		writeError(w, http.StatusBadGateway, "corrupt_transfer", "Agent returned invalid base64 payload")
		return
	}
	sum := sha256.Sum256(raw)
	actualSHA := hex.EncodeToString(sum[:])
	if resp.SHA256 != "" && !strings.EqualFold(actualSHA, resp.SHA256) {
		writeError(w, http.StatusBadGateway, "checksum_mismatch", "File checksum verification failed in transit")
		return
	}

	s.audit.Record(r.Context(), audit.Entry{
		ActorUserID:  &u.ID,
		ActorEmail:   u.Email,
		ActorType:    "user",
		DeviceID:     &dev.ID,
		Action:       "files.read",
		ResourceType: "device_files",
		ResourceID:   rootID + ":" + resp.RelPath,
		Outcome:      "success",
		IPAddress:    audit.ClientIP(r),
		Details:      map[string]any{"size": resp.Size, "sha256": actualSHA, "download": r.URL.Query().Get("download") == "1"},
	})

	if r.URL.Query().Get("download") == "1" {
		safeName := strings.ReplaceAll(path.Base(resp.Name), `"`, "")
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, safeName))
		w.Header().Set("X-Content-SHA256", actualSHA)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(raw)
		return
	}

	var textPreview string
	truncatedPreview := false
	if resp.IsText {
		if len(raw) > 256<<10 {
			textPreview = string(raw[:256<<10])
			truncatedPreview = true
		} else {
			textPreview = string(raw)
		}
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"root_id":           resp.RootID,
		"rel_path":          resp.RelPath,
		"name":              resp.Name,
		"size":              resp.Size,
		"sha256":            actualSHA,
		"is_text":           resp.IsText,
		"text":              textPreview,
		"truncated_preview": truncatedPreview,
	})
}

func (s *Server) handleUploadFile(w http.ResponseWriter, r *http.Request) {
	u := userFromCtx(r)
	deviceID := r.PathValue("id")
	dev, ok := s.requireFileDevice(w, r, deviceID)
	if !ok {
		return
	}
	if !dev.Capabilities.FileWriteEnabled {
		writeError(w, http.StatusConflict, "write_disabled", "File uploads are disabled on this agent (enable with --allow-file-write)")
		return
	}

	// Allow larger JSON body for 5 MiB base64 uploads (~6.7 MiB encoded).
	defer r.Body.Close()
	dec := json.NewDecoder(io.LimitReader(r.Body, 8<<20))
	dec.DisallowUnknownFields()
	var req struct {
		RootID      string `json:"root_id"`
		RelPath     string `json:"rel_path"`
		DataBase64  string `json:"data_base64"`
		ExpectedSHA string `json:"expected_sha256"`
		Overwrite   bool   `json:"overwrite"`
	}
	if err := dec.Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_body", "Invalid JSON upload payload")
		return
	}
	raw, err := base64.StdEncoding.DecodeString(req.DataBase64)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_encoding", "data_base64 must be valid base64")
		return
	}
	if len(raw) > maxFileUploadBytes {
		writeError(w, http.StatusRequestEntityTooLarge, "file_too_large", "Upload exceeds the 5 MiB limit")
		return
	}
	sum := sha256.Sum256(raw)
	actualSHA := hex.EncodeToString(sum[:])
	if req.ExpectedSHA != "" && !strings.EqualFold(strings.TrimSpace(req.ExpectedSHA), actualSHA) {
		writeError(w, http.StatusBadRequest, "checksum_mismatch", "Provided expected_sha256 does not match uploaded bytes")
		return
	}

	resp, err := s.hub.SendFileRequest(r.Context(), dev.ID, auth.GenerateID("fil"), model.FileRequestPayload{
		Op:          "write",
		RootID:      strings.TrimSpace(req.RootID),
		RelPath:     strings.TrimSpace(req.RelPath),
		DataBase64:  req.DataBase64,
		ExpectedSHA: actualSHA,
		Overwrite:   req.Overwrite,
	}, 20*time.Second)
	if err != nil {
		writeFileHubError(w, err)
		return
	}
	if !resp.OK {
		s.audit.Record(r.Context(), audit.Entry{
			ActorUserID:  &u.ID,
			ActorEmail:   u.Email,
			ActorType:    "user",
			DeviceID:     &dev.ID,
			Action:       "files.upload",
			ResourceType: "device_files",
			ResourceID:   req.RootID + ":" + req.RelPath,
			Outcome:      "failure",
			IPAddress:    audit.ClientIP(r),
			Details:      map[string]any{"error_code": resp.ErrorCode, "error": resp.Error},
		})
		writeError(w, fileErrorStatus(resp.ErrorCode), resp.ErrorCode, resp.Error)
		return
	}

	s.audit.Record(r.Context(), audit.Entry{
		ActorUserID:  &u.ID,
		ActorEmail:   u.Email,
		ActorType:    "user",
		DeviceID:     &dev.ID,
		Action:       "files.upload",
		ResourceType: "device_files",
		ResourceID:   resp.RootID + ":" + resp.RelPath,
		Outcome:      "success",
		IPAddress:    audit.ClientIP(r),
		Details:      map[string]any{"size": resp.Size, "sha256": resp.SHA256, "overwrite": req.Overwrite},
	})
	writeJSON(w, http.StatusCreated, map[string]any{
		"root_id":  resp.RootID,
		"rel_path": resp.RelPath,
		"name":     resp.Name,
		"size":     resp.Size,
		"sha256":   resp.SHA256,
	})
}

func (s *Server) requireFileDevice(w http.ResponseWriter, r *http.Request, deviceID string) (model.Device, bool) {
	dev, err := s.store.GetDevice(r.Context(), deviceID)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "not_found", "Device not found")
		return model.Device{}, false
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to load device")
		return model.Device{}, false
	}
	if dev.IsDemo {
		writeError(w, http.StatusUnprocessableEntity, "demo_device", "File browsing is disabled for demo devices.")
		return model.Device{}, false
	}
	if !s.hub.IsAgentConnected(dev.ID) {
		writeError(w, http.StatusConflict, "device_offline", "Device agent is currently offline")
		return model.Device{}, false
	}
	if len(dev.Capabilities.FileRoots) == 0 {
		writeError(w, http.StatusConflict, "files_disabled", "No allowlisted file roots are configured on this agent (start with --file-roots)")
		return model.Device{}, false
	}
	return dev, true
}

func writeFileHubError(w http.ResponseWriter, err error) {
	if errors.Is(err, hub.ErrAgentOffline) {
		writeError(w, http.StatusConflict, "device_offline", "Device agent is currently offline")
		return
	}
	writeError(w, http.StatusGatewayTimeout, "file_request_failed", err.Error())
}

func fileErrorStatus(code string) int {
	switch code {
	case "not_found", "parent_not_found":
		return http.StatusNotFound
	case "permission_denied", "path_rejected", "invalid_root", "write_disabled":
		return http.StatusForbidden
	case "already_exists", "files_disabled":
		return http.StatusConflict
	case "file_too_large":
		return http.StatusRequestEntityTooLarge
	default:
		return http.StatusBadRequest
	}
}

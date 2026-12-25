package api

// Remote access: browser terminal, VNC, temporary port tunnels and streamed
// file transfer. Every endpoint here requires a signed-in browser session; API
// and MCP tokens are never accepted.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/coder/websocket"
	"github.com/vctr/compute-hub/services/core/internal/audit"
	"github.com/vctr/compute-hub/services/core/internal/auth"
	"github.com/vctr/compute-hub/services/core/internal/hub"
	"github.com/vctr/compute-hub/services/core/internal/model"
	"github.com/vctr/compute-hub/services/core/internal/store"
	"github.com/vctr/compute-hub/services/core/internal/tunnel"
)

const (
	ticketTTL       = time.Minute
	streamIdleLimit = 30 * time.Minute
	streamMaxLife   = 8 * time.Hour
)

type remoteTicket struct {
	userID, deviceID, kind string
	expires                time.Time
}

func (s *Server) registerRemoteRoutes() {
	handle := func(pattern string, role model.Role, fn http.HandlerFunc) {
		s.mux.Handle(pattern, s.requireSession(role, fn))
	}
	handle("POST /api/v1/devices/{id}/remote-access", model.RoleAdmin, s.handleRemoteTicket)
	handle("GET /api/v1/devices/{id}/terminal/ws", model.RoleAdmin, s.handleTerminalWS)
	handle("GET /api/v1/devices/{id}/vnc/ws", model.RoleAdmin, s.handleVNCWS)
	handle("GET /api/v1/devices/{id}/forward/ws", model.RoleAdmin, s.handleForwardWS)
	handle("GET /api/v1/tunnels", model.RoleAdmin, s.handleListTunnels)
	handle("POST /api/v1/devices/{id}/tunnels", model.RoleAdmin, s.handleCreateTunnel)
	handle("DELETE /api/v1/tunnels/{id}", model.RoleAdmin, s.handleDeleteTunnel)
	handle("GET /api/v1/devices/{id}/files/download", model.RoleOperator, s.handleDownload)
	handle("PUT /api/v1/devices/{id}/files/stream", model.RoleAdmin, s.handleStreamUpload)
	s.mux.HandleFunc("GET /api/v1/agent/streams/{id}", s.requireAgent(s.handleAgentStream))
}

// requireSession accepts only the session cookie, never a bearer token.
func (s *Server) requireSession(minRole model.Role, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u, ok := s.currentUser(r)
		if !ok {
			writeError(w, http.StatusUnauthorized, "session_required", "Sign in to use remote access")
			return
		}
		if !u.Role.Allows(minRole) {
			writeError(w, http.StatusForbidden, "forbidden", "Your role does not allow this")
			return
		}
		// Unlike ordinary reads, WebSockets must also come from our own origin.
		if (r.Method != http.MethodGet || r.Header.Get("Upgrade") != "") && !auth.IsOriginAllowed(r, s.cfg.AllowedOrigins) {
			writeError(w, http.StatusForbidden, "origin_forbidden", "Request origin is not permitted")
			return
		}
		r = r.WithContext(context.WithValue(r.Context(), userCtxKey, u))
		if !s.allowed(w, r, u, r.PathValue("id"), routePermissions[r.Pattern]) {
			return
		}
		next.ServeHTTP(w, r)
	})
}

// remoteDevice loads the device and checks that it offers the capability.
func (s *Server) remoteDevice(w http.ResponseWriter, r *http.Request, has func(model.DeviceCapabilities) bool, optIn string) (model.Device, bool) {
	dev, err := s.store.GetDevice(r.Context(), r.PathValue("id"))
	switch {
	case errors.Is(err, store.ErrNotFound):
		writeError(w, http.StatusNotFound, "not_found", "Device not found")
	case err != nil:
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to load device")
	case !has(dev.Capabilities):
		writeError(w, http.StatusUnprocessableEntity, "not_enabled", "Not enabled on this device. On the device run: compute-hub-agent configure "+optIn+", then restart the agent.")
	case !s.hub.IsAgentConnected(dev.ID):
		writeError(w, http.StatusConflict, "device_offline", "The device is offline")
	default:
		return dev, true
	}
	return dev, false
}

func (s *Server) auditRemote(r *http.Request, dev model.Device, action, outcome string, details map[string]any) {
	u := userFromCtx(r)
	s.audit.Record(context.WithoutCancel(r.Context()), audit.Entry{
		ActorUserID: &u.ID, ActorEmail: u.Email, ActorType: "user", DeviceID: &dev.ID,
		Action: action, ResourceType: "device", ResourceID: dev.ID, Outcome: outcome,
		IPAddress: audit.ClientIP(r), UserAgent: r.UserAgent(), Details: details,
	})
}

// handleRemoteTicket re-checks the password before a shell or screen opens, so a
// forgotten signed-in browser is not enough.
func (s *Server) handleRemoteTicket(w http.ResponseWriter, r *http.Request) {
	u := userFromCtx(r)
	var req struct {
		Password string `json:"password"`
		Kind     string `json:"kind"`
	}
	if err := decodeJSON(r, &req); err != nil || (req.Kind != "terminal" && req.Kind != "vnc") {
		writeError(w, http.StatusBadRequest, "invalid_body", "kind must be terminal or vnc")
		return
	}
	has, optIn, perm := func(c model.DeviceCapabilities) bool { return c.Terminal }, "--allow-terminal", model.PermTerminal
	if req.Kind == "vnc" {
		perm = model.PermRemoteDesktop
		has, optIn = func(c model.DeviceCapabilities) bool { return c.Tunnels }, "--allow-tunnels"
	}
	if !s.allowed(w, r, u, r.PathValue("id"), perm) {
		return
	}
	dev, ok := s.remoteDevice(w, r, has, optIn)
	if !ok {
		return
	}
	_, hash, err := s.store.GetUserByEmail(r.Context(), u.Email)
	if err != nil || !s.passwordAttempt(u.ID, func() bool { return auth.VerifyPassword(req.Password, hash) }) {
		s.auditRemote(r, dev, "remote."+req.Kind+".denied", "denied", map[string]any{"reason": "password"})
		writeError(w, http.StatusForbidden, "password_required", "Wrong password, or too many attempts. Wait a few minutes.")
		return
	}
	ticket, _, _, err := auth.GenerateToken("tkt_", 24)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to create ticket")
		return
	}
	s.ticketMu.Lock()
	for k, t := range s.remoteTickets {
		if time.Now().After(t.expires) {
			delete(s.remoteTickets, k)
		}
	}
	s.remoteTickets[ticket] = remoteTicket{userID: u.ID, deviceID: dev.ID, kind: req.Kind, expires: time.Now().Add(ticketTTL)}
	s.ticketMu.Unlock()
	writeJSON(w, http.StatusOK, map[string]any{"ticket": ticket})
}

// passwordAttempt allows five failures per user in five minutes.
func (s *Server) passwordAttempt(userID string, verify func() bool) bool {
	s.ticketMu.Lock()
	recent := s.passwordFailures[userID][:0]
	for _, t := range s.passwordFailures[userID] {
		if time.Since(t) < 5*time.Minute {
			recent = append(recent, t)
		}
	}
	s.passwordFailures[userID] = recent
	blocked := len(recent) >= 5
	s.ticketMu.Unlock()
	if blocked {
		return false
	}
	if verify() {
		return true
	}
	s.ticketMu.Lock()
	s.passwordFailures[userID] = append(s.passwordFailures[userID], time.Now())
	s.ticketMu.Unlock()
	return false
}

func (s *Server) redeemTicket(r *http.Request, kind string) bool {
	id := r.URL.Query().Get("ticket")
	s.ticketMu.Lock()
	defer s.ticketMu.Unlock()
	t, ok := s.remoteTickets[id]
	delete(s.remoteTickets, id)
	return ok && t.kind == kind && t.deviceID == r.PathValue("id") && t.userID == userFromCtx(r).ID && time.Now().Before(t.expires)
}

func (s *Server) openStream(ctx context.Context, deviceID string, request map[string]any) (*hub.Stream, error) {
	id := strings.ToLower(auth.GenerateID("str"))
	return s.hub.OpenStream(ctx, deviceID, id, request)
}

func (s *Server) handleAgentStream(w http.ResponseWriter, r *http.Request) {
	dev := agentFromCtx(r)
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
	if err != nil {
		return
	}
	conn.SetReadLimit(1 << 20)
	st := s.hub.AttachStream(dev.ID, r.PathValue("id"), conn)
	if st == nil {
		_ = conn.Close(websocket.StatusPolicyViolation, "unknown stream")
		return
	}
	<-st.Done()
}

// pipe copies messages both ways until either side closes, the stream is idle
// too long or it reaches its maximum age.
func pipe(ctx context.Context, browser, agent *websocket.Conn) {
	ctx, cancel := context.WithTimeout(ctx, streamMaxLife)
	defer cancel()
	idle := time.AfterFunc(streamIdleLimit, cancel)
	defer idle.Stop()
	copyMessages := func(dst, src *websocket.Conn) {
		defer cancel()
		for {
			typ, data, err := src.Read(ctx)
			if err != nil {
				return
			}
			idle.Reset(streamIdleLimit)
			if dst.Write(ctx, typ, data) != nil {
				return
			}
		}
	}
	go copyMessages(agent, browser)
	copyMessages(browser, agent)
}

// browserStream opens the agent side first, so failures are ordinary HTTP errors.
func (s *Server) browserStream(w http.ResponseWriter, r *http.Request, dev model.Device, kind string, request map[string]any) {
	st, err := s.openStream(r.Context(), dev.ID, request)
	if err != nil {
		s.auditRemote(r, dev, "remote."+kind+".failed", "failure", map[string]any{"error": err.Error()})
		// Browsers hide HTTP errors of WebSocket handshakes, so say it in the close reason.
		if conn, aerr := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true}); aerr == nil {
			reason := err.Error()
			if len(reason) > 120 {
				reason = reason[:120]
			}
			_ = conn.Close(websocket.StatusTryAgainLater, reason)
		}
		return
	}
	defer st.Close()
	// Origin was verified in requireSession.
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true, Subprotocols: []string{"binary"}})
	if err != nil {
		return
	}
	defer conn.CloseNow()
	conn.SetReadLimit(1 << 20)
	started := time.Now()
	s.auditRemote(r, dev, "remote."+kind+".opened", "success", nil)
	ctx, done := s.track(r.Context(), userFromCtx(r), dev.ID, routePermissions[r.Pattern], model.RoleAdmin)
	pipe(ctx, conn, st.Conn)
	done()
	s.auditRemote(r, dev, "remote."+kind+".closed", "success", map[string]any{"seconds": int(time.Since(started).Seconds())})
	_ = conn.Close(websocket.StatusNormalClosure, "closed")
}

func (s *Server) handleTerminalWS(w http.ResponseWriter, r *http.Request) {
	if !s.redeemTicket(r, "terminal") {
		writeError(w, http.StatusForbidden, "ticket_required", "Confirm your password to open a terminal")
		return
	}
	dev, ok := s.remoteDevice(w, r, func(c model.DeviceCapabilities) bool { return c.Terminal }, "--allow-terminal")
	if !ok {
		return
	}
	cols, _ := strconv.Atoi(r.URL.Query().Get("cols"))
	rows, _ := strconv.Atoi(r.URL.Query().Get("rows"))
	s.browserStream(w, r, dev, "terminal", map[string]any{"kind": "terminal", "cols": cols, "rows": rows})
}

func (s *Server) handleVNCWS(w http.ResponseWriter, r *http.Request) {
	if !s.redeemTicket(r, "vnc") {
		writeError(w, http.StatusForbidden, "ticket_required", "Confirm your password to share the screen")
		return
	}
	dev, ok := s.remoteDevice(w, r, func(c model.DeviceCapabilities) bool { return c.Tunnels }, "--allow-tunnels")
	if !ok {
		return
	}
	s.browserStream(w, r, dev, "vnc", map[string]any{"kind": "tcp", "port": 5900})
}

// handleForwardWS carries one TCP connection for `orbit forward`.
func (s *Server) handleForwardWS(w http.ResponseWriter, r *http.Request) {
	port, _ := strconv.Atoi(r.URL.Query().Get("port"))
	if port < 1 || port > 65535 {
		writeError(w, http.StatusBadRequest, "invalid_port", "port is required")
		return
	}
	dev, ok := s.remoteDevice(w, r, func(c model.DeviceCapabilities) bool { return c.Tunnels }, "--allow-tunnels")
	if !ok {
		return
	}
	s.browserStream(w, r, dev, "forward", map[string]any{"kind": "tcp", "port": port})
}

func (s *Server) handleListTunnels(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"tunnels": s.tunnels.List()})
}

func (s *Server) handleCreateTunnel(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Port       int `json:"port"`
		TTLMinutes int `json:"ttl_minutes"`
	}
	if err := decodeJSON(r, &req); err != nil || req.Port < 1 || req.Port > 65535 {
		writeError(w, http.StatusBadRequest, "invalid_port", "A port between 1 and 65535 is required")
		return
	}
	dev, ok := s.remoteDevice(w, r, func(c model.DeviceCapabilities) bool { return c.Tunnels }, "--allow-tunnels")
	if !ok {
		return
	}
	deviceID, port := dev.ID, req.Port
	dial := func(ctx context.Context) (io.ReadWriteCloser, error) {
		st, err := s.openStream(ctx, deviceID, map[string]any{"kind": "tcp", "port": port})
		if err != nil {
			return nil, err
		}
		return streamConn{Conn: websocket.NetConn(context.Background(), st.Conn, websocket.MessageBinary), stream: st}, nil
	}
	t, err := s.tunnels.Open(tunnel.Tunnel{
		ID: auth.GenerateID("tun"), DeviceID: dev.ID, DeviceName: dev.Name, Port: port,
		ClientIP: audit.ClientIP(r), CreatedBy: userFromCtx(r).Email,
	}, time.Duration(req.TTLMinutes)*time.Minute, dial, func(t tunnel.Tunnel) {
		s.hub.Broadcast("tunnel.updated", map[string]string{"id": t.ID, "state": "closed"})
	})
	if err != nil {
		writeError(w, http.StatusConflict, "tunnel_failed", err.Error())
		return
	}
	s.auditRemote(r, dev, "tunnel.opened", "success", map[string]any{"port": port, "address": t.Address, "expires_at": t.ExpiresAt})
	s.hub.Broadcast("tunnel.updated", map[string]string{"id": t.ID, "state": "open"})
	writeJSON(w, http.StatusCreated, map[string]any{"tunnel": t})
}

type streamConn struct {
	io.ReadWriteCloser
	Conn   io.ReadWriteCloser
	stream *hub.Stream
}

func (c streamConn) Read(p []byte) (int, error)  { return c.Conn.Read(p) }
func (c streamConn) Write(p []byte) (int, error) { return c.Conn.Write(p) }
func (c streamConn) Close() error {
	c.stream.Close()
	return nil
}

func (s *Server) handleDeleteTunnel(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	for _, t := range s.tunnels.List() {
		if t.ID == id && s.tunnels.Close(id) {
			s.auditRemote(r, model.Device{ID: t.DeviceID}, "tunnel.closed", "success", map[string]any{"port": t.Port})
			w.WriteHeader(http.StatusNoContent)
			return
		}
	}
	writeError(w, http.StatusNotFound, "not_found", "Tunnel not found")
}

func fileTarget(w http.ResponseWriter, r *http.Request) (root, rel string, ok bool) {
	root, rel = r.URL.Query().Get("root"), r.URL.Query().Get("path")
	if root == "" || rel == "" || strings.ContainsRune(rel, 0) {
		writeError(w, http.StatusBadRequest, "invalid_path", "root and path are required")
		return "", "", false
	}
	return root, rel, true
}

func (s *Server) handleDownload(w http.ResponseWriter, r *http.Request) {
	root, rel, ok := fileTarget(w, r)
	if !ok {
		return
	}
	dev, ok := s.remoteDevice(w, r, func(c model.DeviceCapabilities) bool { return c.FileStream }, "--file-roots <folders>")
	if !ok {
		return
	}
	st, err := s.openStream(r.Context(), dev.ID, map[string]any{"kind": "file_get", "root_id": root, "path": rel})
	if err != nil {
		writeError(w, http.StatusBadGateway, "download_failed", err.Error())
		return
	}
	defer st.Close()
	name := path.Base(strings.ReplaceAll(rel, "\\", "/"))
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name}))
	w.Header().Set("Content-Length", strconv.FormatInt(st.Size, 10))
	sum := sha256.New()
	for {
		typ, data, err := st.Conn.Read(r.Context())
		if err != nil {
			panic(http.ErrAbortHandler) // the browser must see a broken download, not a short file
		}
		if typ == websocket.MessageBinary {
			sum.Write(data)
			if _, err := w.Write(data); err != nil {
				return
			}
			continue
		}
		var m hub.StreamMessage
		if json.Unmarshal(data, &m) != nil || m.Type != "done" || m.SHA256 != hex.EncodeToString(sum.Sum(nil)) {
			panic(http.ErrAbortHandler)
		}
		s.auditRemote(r, dev, "file.downloaded", "success", map[string]any{"path": rel, "bytes": st.Size})
		return
	}
}

func (s *Server) handleStreamUpload(w http.ResponseWriter, r *http.Request) {
	// Whoever is refused has often sent (part of) the file already. Closing the
	// connection with it unread resets it, and the answer is lost with it. Go
	// reads the rest itself, but not for clients that ask for "Connection: close".
	defer func() { _, _ = io.CopyN(io.Discard, r.Body, 256<<10) }()
	root, rel, ok := fileTarget(w, r)
	if !ok {
		return
	}
	dev, ok := s.remoteDevice(w, r, func(c model.DeviceCapabilities) bool { return c.FileStream && c.FileWriteEnabled }, "--file-roots <folders> --allow-file-write")
	if !ok {
		return
	}
	st, err := s.openStream(r.Context(), dev.ID, map[string]any{
		"kind": "file_put", "root_id": root, "path": rel, "overwrite": r.URL.Query().Get("overwrite") == "true",
	})
	if err != nil {
		writeError(w, http.StatusConflict, "upload_refused", err.Error())
		return
	}
	defer st.Close()
	sum := sha256.New()
	var total int64
	buf := make([]byte, 64<<10)
	for {
		n, rerr := r.Body.Read(buf)
		if n > 0 {
			sum.Write(buf[:n])
			total += int64(n)
			if err := st.Conn.Write(r.Context(), websocket.MessageBinary, buf[:n]); err != nil {
				writeError(w, http.StatusBadGateway, "upload_failed", "The device stopped receiving the file")
				return
			}
		}
		if errors.Is(rerr, io.EOF) {
			break
		}
		if rerr != nil {
			return // client gave up; the agent discards the partial file
		}
	}
	sha := hex.EncodeToString(sum.Sum(nil))
	done, _ := json.Marshal(hub.StreamMessage{Type: "done", SHA256: sha})
	if err := st.Conn.Write(r.Context(), websocket.MessageText, done); err != nil {
		writeError(w, http.StatusBadGateway, "upload_failed", "The device stopped receiving the file")
		return
	}
	_, data, err := st.Conn.Read(r.Context())
	var m hub.StreamMessage
	if err != nil || json.Unmarshal(data, &m) != nil || m.Type != "ok" {
		msg := m.Message
		if msg == "" {
			msg = "The device did not confirm the file"
		}
		writeError(w, http.StatusBadGateway, "upload_failed", msg)
		return
	}
	s.auditRemote(r, dev, "file.uploaded", "success", map[string]any{"path": rel, "bytes": total, "sha256": sha})
	writeJSON(w, http.StatusOK, map[string]any{"bytes": total, "sha256": sha})
}

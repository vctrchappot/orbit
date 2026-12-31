package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/vctr/compute-hub/services/core/internal/actions"
	"github.com/vctr/compute-hub/services/core/internal/audit"
	"github.com/vctr/compute-hub/services/core/internal/auth"
	"github.com/vctr/compute-hub/services/core/internal/ci"
	"github.com/vctr/compute-hub/services/core/internal/config"
	"github.com/vctr/compute-hub/services/core/internal/energy"
	"github.com/vctr/compute-hub/services/core/internal/extensions"
	"github.com/vctr/compute-hub/services/core/internal/hub"
	"github.com/vctr/compute-hub/services/core/internal/model"
	"github.com/vctr/compute-hub/services/core/internal/notify"
	"github.com/vctr/compute-hub/services/core/internal/releases"
	"github.com/vctr/compute-hub/services/core/internal/sessions"
	"github.com/vctr/compute-hub/services/core/internal/store"
	"github.com/vctr/compute-hub/services/core/internal/tunnel"
	"github.com/vctr/compute-hub/services/core/internal/wake"
	"github.com/vctr/compute-hub/services/core/internal/wol"
	"github.com/vctr/compute-hub/services/core/internal/workflows"
)

type Server struct {
	cfg        config.Config
	store      *store.Store
	hub        *hub.Hub
	audit      *audit.Recorder
	wol        wol.Sender
	setupGate  *auth.SetupTokenGate
	sessions   *sessions.Broker
	workflows  *workflows.Runner
	ci         *ci.Manager
	notify     *notify.Service
	ticketMu   sync.Mutex
	liveMu     sync.Mutex
	live       map[*liveUse]bool // guarded by liveMu
	security   *securityState
	energy     *energy.Tracker
	workloads  *workloadState
	services   *serviceState
	sshTickets map[string]pendingSSHTicket
	logger     *slog.Logger
	mux        *http.ServeMux
	startedAt  time.Time

	remoteTickets   map[string]remoteTicket // guarded by ticketMu
	passwordGuesses *attempts               // by user
	loginGuesses    *attempts               // by address
	tunnels         *tunnel.Manager
	updateMu        sync.Mutex // one server update request at a time
	queueMu         sync.Mutex // one dispatch of queued agent updates at a time
	startUpdater    func(context.Context, string) error
}

type ctxKey string

const (
	userCtxKey   ctxKey = "auth_user"
	scopesCtxKey ctxKey = "api_token_scopes"
)

func NewServer(cfg config.Config, st *store.Store, h *hub.Hub, aud *audit.Recorder, wolSender wol.Sender, setupGate *auth.SetupTokenGate, logger *slog.Logger) *Server {
	s := &Server{
		cfg:        cfg,
		store:      st,
		hub:        h,
		audit:      aud,
		wol:        wolSender,
		setupGate:  setupGate,
		sessions:   sessions.NewBroker(),
		workflows:  workflows.NewRunner(cfg, st, h, aud, wolSender, logger),
		sshTickets: make(map[string]pendingSSHTicket),
		logger:     logger,
		mux:        http.NewServeMux(),
		startedAt:  time.Now().UTC(),

		startUpdater: startUpdaterUnit,
		live:         map[*liveUse]bool{},
		security:     newSecurityState(cfg, logger),
		workloads:    newWorkloadState(),
		services:     newServiceState(),

		remoteTickets:   map[string]remoteTicket{},
		passwordGuesses: newAttempts(5, 5*time.Minute),
		loginGuesses:    newAttempts(loginLimit, loginWindow),
		tunnels:         &tunnel.Manager{Host: cfg.TunnelHost},
	}
	if s.tunnels.Host == "" {
		s.tunnels.Host = tunnel.DefaultHost()
	}
	s.workflows.RemoteUse = func(deviceID string) int {
		n := s.hub.ActiveStreams(deviceID)
		for _, t := range s.tunnels.List() {
			if t.DeviceID == deviceID {
				n += t.Active
			}
		}
		return n
	}
	s.workflows.Allowed = s.stepAllowed
	s.notify = s.newNotify()
	s.workflows.Notify = s.notify.Send
	s.ci = s.newCI()
	s.energy = energy.New(st, cfg.EnergyDir, cfg.HeartbeatTimeout, logger)
	if err := s.energy.Load(context.Background()); err != nil {
		logger.Error("energy settings could not be loaded", "error", err)
	}
	s.routes()
	return s
}

// StartBackground launches background control-plane workers (workflow scheduler).
func (s *Server) StartBackground(ctx context.Context) {
	go s.workflows.RunScheduler(ctx)
	go s.ci.Run(ctx)
	go s.runDeployments(ctx)
	go s.runAlerts(ctx)
	go s.runSecurity(ctx)
	go s.energy.Run(ctx)
}

func (s *Server) Handler() http.Handler {
	return s.withSecurityHeaders(s.withRequestLogging(drainBody(s.mux)))
}

// drainBody reads what a handler left of a small request. Go does not do that when
// the client asked to close the connection, and the system then resets it, so
// that the client can lose the end of the answer.
func drainBody(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		next.ServeHTTP(w, r)
		if r.ContentLength > 0 && r.ContentLength <= 64<<10 {
			_, _ = io.Copy(io.Discard, r.Body)
		}
	})
}

func (s *Server) routes() {
	s.registerRemoteRoutes()
	s.registerUpdateRoutes()
	s.registerCIRoutes()
	s.registerFleetRoutes()
	s.registerTimelineRoutes()
	s.registerNotificationRoutes()
	s.registerAccessRoutes()
	s.registerSecurityRoutes()
	s.registerEnergyRoutes()
	s.registerWorkloadRoutes()
	s.registerServiceAdminRoutes()
	s.registerServiceRoutes()

	// Health
	s.mux.HandleFunc("GET /healthz", s.handleHealthz)
	s.mux.HandleFunc("GET /readyz", s.handleReadyz)

	// Auth
	s.mux.HandleFunc("GET /api/v1/auth/status", s.handleAuthStatus)
	s.mux.HandleFunc("POST /api/v1/auth/setup", s.handleAuthSetup)
	s.mux.HandleFunc("POST /api/v1/auth/login", s.handleAuthLogin)
	s.mux.HandleFunc("POST /api/v1/auth/logout", s.handleAuthLogout)
	s.mux.Handle("GET /api/v1/auth/me", s.requireAuth(model.RoleViewer, http.HandlerFunc(s.handleAuthMe)))
	s.mux.Handle("GET /api/v1/users", s.requireAuth(model.RoleAdmin, http.HandlerFunc(s.handleListUsers)))

	// System & capabilities
	s.mux.Handle("GET /api/v1/capabilities", s.requireAuth(model.RoleViewer, http.HandlerFunc(s.handleCapabilities)))
	s.mux.Handle("GET /api/v1/ws/events", s.requireAuth(model.RoleViewer, http.HandlerFunc(s.handleEventsWS)))

	// Devices
	s.mux.Handle("GET /api/v1/devices", s.requireAuth(model.RoleViewer, http.HandlerFunc(s.handleListDevices)))
	s.mux.Handle("POST /api/v1/devices", s.requireAuth(model.RoleOperator, http.HandlerFunc(s.handleCreateDevice)))
	s.mux.Handle("GET /api/v1/devices/{id}", s.requireAuth(model.RoleViewer, http.HandlerFunc(s.handleGetDevice)))
	s.mux.Handle("PATCH /api/v1/devices/{id}", s.requireAuth(model.RoleOperator, http.HandlerFunc(s.handleUpdateDevice)))
	s.mux.Handle("DELETE /api/v1/devices/{id}", s.requireAuth(model.RoleAdmin, http.HandlerFunc(s.handleDeleteDevice)))
	s.mux.Handle("POST /api/v1/devices/{id}/wake", s.requireAuth(model.RoleOperator, http.HandlerFunc(s.handleWakeDevice)))
	s.mux.Handle("GET /api/v1/devices/{id}/wake-diagnostics", s.requireAuth(model.RoleViewer, http.HandlerFunc(s.handleWakeDiagnostics)))
	s.mux.Handle("POST /api/v1/devices/{id}/probe", s.requireAuth(model.RoleViewer, http.HandlerFunc(s.handleProbeDevice)))
	s.mux.Handle("POST /api/v1/network/probe-all", s.requireAuth(model.RoleOperator, http.HandlerFunc(s.handleProbeAllNetwork)))
	s.mux.Handle("GET /api/v1/devices/{id}/metrics", s.requireAuth(model.RoleViewer, http.HandlerFunc(s.handleDeviceMetricHistory)))
	s.mux.Handle("POST /api/v1/devices/{id}/actions", s.requireAuth(model.RoleViewer, http.HandlerFunc(s.handleDeviceAction)))
	s.mux.Handle("POST /api/v1/devices/{id}/revoke-agent", s.requireAuth(model.RoleAdmin, http.HandlerFunc(s.handleRevokeAgent)))

	// Enrollment tokens & agent endpoints
	s.mux.Handle("GET /api/v1/enrollment-tokens", s.requireAuth(model.RoleAdmin, http.HandlerFunc(s.handleListEnrollmentTokens)))
	s.mux.Handle("POST /api/v1/enrollment-tokens", s.requireAuth(model.RoleAdmin, http.HandlerFunc(s.handleCreateEnrollmentToken)))
	s.mux.Handle("DELETE /api/v1/enrollment-tokens/{id}", s.requireAuth(model.RoleAdmin, http.HandlerFunc(s.handleRevokeEnrollmentToken)))
	s.mux.HandleFunc("POST /api/v1/agent/enroll", s.handleAgentEnroll)
	s.mux.HandleFunc("GET /api/v1/agent/ws", s.handleAgentWS)
	s.mux.HandleFunc("GET /api/v1/agent/install/{os}", s.handleInstallScript)
	s.mux.HandleFunc("GET /api/v1/agent/install/files/{platform}/{name}", s.handleInstallFile)
	s.mux.Handle("GET /api/v1/agent-releases", s.requireAuth(model.RoleViewer, http.HandlerFunc(s.handleAgentReleaseInfo)))
	s.mux.HandleFunc("GET /api/v1/agent/releases/manifest", s.requireAnyAgent(s.handleAgentReleaseManifest))
	s.mux.HandleFunc("GET /api/v1/agent/releases/files/{platform}/{name}", s.requireAnyAgent(s.handleAgentReleaseFile))

	// Audit logs & history
	s.mux.Handle("GET /api/v1/audit-logs", s.requireAuth(model.RoleViewer, http.HandlerFunc(s.handleListAuditLogs)))
	s.mux.Handle("GET /api/v1/wake-requests", s.requireAuth(model.RoleViewer, http.HandlerFunc(s.handleListWakeRequests)))
	s.mux.Handle("GET /api/v1/actions", s.requireAuth(model.RoleViewer, http.HandlerFunc(s.handleListActions)))

	// Interactive Sessions & Remote Desktop Launchers (v0.4)
	s.mux.Handle("GET /api/v1/sessions", s.requireAuth(model.RoleViewer, http.HandlerFunc(s.handleListSessions)))
	s.mux.Handle("POST /api/v1/devices/{id}/sessions", s.requireAuth(model.RoleOperator, http.HandlerFunc(s.handleCreateSession)))
	s.mux.Handle("GET /api/v1/sessions/{id}/ws", s.requireAuth(model.RoleOperator, http.HandlerFunc(s.handleSessionWS)))
	s.mux.Handle("POST /api/v1/sessions/{id}/terminate", s.requireAuth(model.RoleOperator, http.HandlerFunc(s.handleTerminateSession)))
	s.mux.Handle("GET /api/v1/devices/{id}/remote-desktop", s.requireAuth(model.RoleViewer, http.HandlerFunc(s.handleRemoteDesktop)))

	// Scoped File Browser (v0.4)
	s.mux.Handle("GET /api/v1/devices/{id}/files", s.requireAuth(model.RoleOperator, http.HandlerFunc(s.handleListFiles)))
	s.mux.Handle("GET /api/v1/devices/{id}/files/content", s.requireAuth(model.RoleOperator, http.HandlerFunc(s.handleReadFile)))
	s.mux.Handle("POST /api/v1/devices/{id}/files/upload", s.requireAuth(model.RoleAdmin, http.HandlerFunc(s.handleUploadFile)))

	// Workflows & Persistent Jobs (v0.5)
	s.mux.Handle("GET /api/v1/workflows", s.requireAuth(model.RoleViewer, http.HandlerFunc(s.handleListWorkflows)))
	s.mux.Handle("POST /api/v1/workflows", s.requireAuth(model.RoleOperator, http.HandlerFunc(s.handleCreateWorkflow)))
	s.mux.Handle("PATCH /api/v1/workflows/{id}", s.requireAuth(model.RoleOperator, http.HandlerFunc(s.handleUpdateWorkflow)))
	s.mux.Handle("DELETE /api/v1/workflows/{id}", s.requireAuth(model.RoleAdmin, http.HandlerFunc(s.handleDeleteWorkflow)))
	s.mux.Handle("POST /api/v1/workflows/{id}/run", s.requireAuth(model.RoleOperator, http.HandlerFunc(s.handleRunWorkflow)))
	s.mux.Handle("GET /api/v1/jobs", s.requireAuth(model.RoleViewer, http.HandlerFunc(s.handleListJobs)))
	s.mux.Handle("GET /api/v1/jobs/{id}", s.requireAuth(model.RoleViewer, http.HandlerFunc(s.handleGetJob)))
	s.mux.Handle("POST /api/v1/jobs/{id}/cancel", s.requireAuth(model.RoleOperator, http.HandlerFunc(s.handleCancelJob)))

	// Scoped API / MCP Tokens (v0.6 — admin cookie auth only)
	s.mux.Handle("GET /api/v1/api-tokens", s.requireAuth(model.RoleAdmin, http.HandlerFunc(s.handleListAPITokens)))
	s.mux.Handle("POST /api/v1/api-tokens", s.requireAuth(model.RoleAdmin, http.HandlerFunc(s.handleCreateAPIToken)))
	s.mux.Handle("DELETE /api/v1/api-tokens/{id}", s.requireAuth(model.RoleAdmin, http.HandlerFunc(s.handleRevokeAPIToken)))
}

// ---------- Middleware ----------

func (s *Server) withSecurityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Referrer-Policy", "no-referrer")
		next.ServeHTTP(w, r)
	})
}

func (s *Server) withRequestLogging(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		next.ServeHTTP(w, r)
		if r.URL.Path != "/healthz" {
			s.logger.Debug("http request",
				"method", r.Method,
				"path", r.URL.Path,
				"duration_ms", time.Since(start).Milliseconds(),
				"ip", audit.ClientIP(r),
			)
		}
	})
}

func (s *Server) currentUser(r *http.Request) (model.User, bool) {
	c, err := r.Cookie(auth.SessionCookieName)
	if err != nil || strings.TrimSpace(c.Value) == "" {
		return model.User{}, false
	}
	u, err := s.store.GetSessionUser(r.Context(), auth.HashToken(c.Value))
	if err != nil {
		return model.User{}, false
	}
	return u, true
}

func (s *Server) requireAuth(minRole model.Role, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		actorType := "user"
		u, ok := s.currentUser(r)
		if !ok {
			if tokUser, tok, tokOK := s.authenticateBearerAPIToken(r); tokOK {
				reqScope, allowed := requiredScopeForAPIToken(r.Method, r.URL.Path)
				if !allowed || !slices.Contains(tok.Scopes, reqScope) {
					s.audit.Record(r.Context(), audit.Entry{
						ActorUserID:  &tokUser.ID,
						ActorEmail:   tokUser.Email,
						ActorType:    "mcp",
						Action:       "authz.token_scope_denied",
						ResourceType: "endpoint",
						ResourceID:   r.Method + " " + r.URL.Path,
						Outcome:      "denied",
						IPAddress:    audit.ClientIP(r),
						UserAgent:    r.UserAgent(),
						Details:      map[string]any{"token_prefix": tok.TokenPrefix, "required_scope": reqScope},
					})
					writeError(w, http.StatusForbidden, "scope_denied", "API token lacks required scope for this endpoint")
					return
				}
				u = tokUser
				ok = true
				actorType = "mcp"
				r = r.WithContext(context.WithValue(r.Context(), scopesCtxKey, tok.Scopes))
			}
		} else if r.Method != http.MethodGet && r.Method != http.MethodHead && r.Method != http.MethodOptions {
			if !auth.IsOriginAllowed(r, s.cfg.AllowedOrigins) {
				writeError(w, http.StatusForbidden, "origin_forbidden", "Request origin is not permitted")
				return
			}
		}
		if !ok {
			writeError(w, http.StatusUnauthorized, "unauthorized", "Authentication required")
			return
		}
		if !u.Role.Allows(minRole) {
			s.audit.Record(r.Context(), audit.Entry{
				ActorUserID:  &u.ID,
				ActorEmail:   u.Email,
				ActorType:    actorType,
				Action:       "authz.denied",
				ResourceType: "endpoint",
				ResourceID:   r.Method + " " + r.URL.Path,
				Outcome:      "denied",
				IPAddress:    audit.ClientIP(r),
				UserAgent:    r.UserAgent(),
				Details:      map[string]any{"required_role": string(minRole), "user_role": string(u.Role)},
			})
			writeError(w, http.StatusForbidden, "forbidden", "Insufficient role permissions")
			return
		}
		ctx := context.WithValue(r.Context(), userCtxKey, u)
		ctx = context.WithValue(ctx, actorTypeCtxKey, actorType)
		if !s.allowed(w, r.WithContext(ctx), u, r.PathValue("id"), routePermissions[r.Pattern]) {
			return
		}
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

func userFromCtx(r *http.Request) model.User {
	u, _ := r.Context().Value(userCtxKey).(model.User)
	return u
}

// mayReadAudit is false for API tokens that do not have the scope for it.
func mayReadAudit(r *http.Request) bool {
	scopes, token := r.Context().Value(scopesCtxKey).([]string)
	return !token || slices.Contains(scopes, "read:audit")
}

// ---------- JSON Helpers ----------

func writeJSON(w http.ResponseWriter, status int, data any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(data)
}

func writeError(w http.ResponseWriter, status int, code, message string) {
	if sw, ok := w.(*serviceWriter); ok {
		sw.fail(status, code, message)
		return
	}
	writeJSON(w, status, map[string]any{
		"error": map[string]string{
			"code":    code,
			"message": message,
		},
	})
}

func decodeJSON(r *http.Request, dst any) error {
	defer r.Body.Close()
	limited := io.LimitReader(r.Body, 1<<20) // 1 MiB max body
	dec := json.NewDecoder(limited)
	dec.DisallowUnknownFields()
	return dec.Decode(dst)
}

func (s *Server) setSessionCookie(w http.ResponseWriter, rawToken string) {
	http.SetCookie(w, &http.Cookie{
		Name:     auth.SessionCookieName,
		Value:    rawToken,
		Path:     "/",
		HttpOnly: true,
		Secure:   s.cfg.CookieSecure,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   int(s.cfg.SessionTTL.Seconds()),
	})
}

func (s *Server) clearSessionCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name:     auth.SessionCookieName,
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		Secure:   s.cfg.CookieSecure,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   -1,
	})
}

// ---------- Health Handlers ----------

func (s *Server) handleHealthz(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"status":         "ok",
		"version":        s.cfg.Version,
		"uptime_seconds": int64(time.Since(s.startedAt).Seconds()),
	})
}

func (s *Server) handleReadyz(w http.ResponseWriter, r *http.Request) {
	if err := s.store.Ping(r.Context()); err != nil {
		writeError(w, http.StatusServiceUnavailable, "db_unavailable", "Database check failed")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"status":           "ready",
		"connected_agents": s.hub.ConnectedCount(),
	})
}

// ---------- Auth Handlers ----------

func (s *Server) handleAuthStatus(w http.ResponseWriter, r *http.Request) {
	count, err := s.store.CountUsers(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to read auth state")
		return
	}
	user, authed := s.currentUser(r)
	var userPtr *model.User
	if authed {
		userPtr = &user
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"needs_setup":         count == 0,
		"setup_token_enabled": count == 0 && s.setupGate.Enabled(),
		"authenticated":       authed,
		"user":                userPtr,
		"version":             s.cfg.Version,
	})
}

func (s *Server) handleAuthSetup(w http.ResponseWriter, r *http.Request) {
	if !auth.IsOriginAllowed(r, s.cfg.AllowedOrigins) {
		writeError(w, http.StatusForbidden, "origin_forbidden", "Request origin is not permitted")
		return
	}
	count, err := s.store.CountUsers(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Database error")
		return
	}
	if count > 0 {
		writeError(w, http.StatusForbidden, "already_initialized", "Initial admin account already exists")
		return
	}
	var req struct {
		SetupToken string `json:"setup_token"`
		Email      string `json:"email"`
		Name       string `json:"name"`
		Password   string `json:"password"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_body", "Invalid JSON payload")
		return
	}
	if !s.setupGate.Verify(req.SetupToken) {
		s.audit.Record(r.Context(), audit.Entry{
			ActorType:    "system",
			ActorEmail:   req.Email,
			Action:       "auth.setup_failed",
			ResourceType: "user",
			Outcome:      "denied",
			IPAddress:    audit.ClientIP(r),
			UserAgent:    r.UserAgent(),
			Details:      map[string]any{"reason": "invalid_setup_token"},
		})
		writeError(w, http.StatusForbidden, "invalid_setup_token", "Invalid one-time setup token")
		return
	}
	email := strings.TrimSpace(req.Email)
	if !strings.Contains(email, "@") {
		writeError(w, http.StatusBadRequest, "invalid_email", "A valid email address is required")
		return
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		name = "Owner"
	}
	hash, err := auth.HashPassword(req.Password)
	if err != nil {
		writeError(w, http.StatusBadRequest, "weak_password", err.Error())
		return
	}

	user, err := s.store.CreateUser(r.Context(), email, name, hash, model.RoleAdmin)
	if err != nil {
		writeError(w, http.StatusConflict, "user_exists", "Unable to create admin user")
		return
	}
	s.setupGate.Consume()

	rawSess, sessHash, _, err := auth.GenerateToken("chs_", 32)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to create session")
		return
	}
	if err := s.store.CreateSession(r.Context(), user.ID, sessHash, audit.ClientIP(r), r.UserAgent(), s.cfg.SessionTTL); err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to store session")
		return
	}
	_ = s.store.TouchUserLogin(r.Context(), user.ID)
	s.setSessionCookie(w, rawSess)

	s.audit.Record(r.Context(), audit.Entry{
		ActorUserID:  &user.ID,
		ActorEmail:   user.Email,
		ActorType:    "user",
		Action:       "auth.setup_completed",
		ResourceType: "user",
		ResourceID:   user.ID,
		Outcome:      "success",
		IPAddress:    audit.ClientIP(r),
		UserAgent:    r.UserAgent(),
	})

	writeJSON(w, http.StatusCreated, map[string]any{"user": user})
}

func (s *Server) handleAuthLogin(w http.ResponseWriter, r *http.Request) {
	if !auth.IsOriginAllowed(r, s.cfg.AllowedOrigins) {
		writeError(w, http.StatusForbidden, "origin_forbidden", "Request origin is not permitted")
		return
	}
	var req struct {
		Email    string `json:"email"`
		Password string `json:"password"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_body", "Invalid JSON payload")
		return
	}
	user, hash, err := s.store.GetUserByEmail(r.Context(), req.Email)
	ip := audit.ClientIP(r)
	guesses, ok := s.loginGuesses.begin(ip)
	if !ok {
		writeError(w, http.StatusTooManyRequests, "too_many_attempts", "Too many failed attempts. Wait a few minutes.")
		return
	}
	if err != nil {
		hash = auth.NobodysHash // as much work as for a real account, so that the time tells nothing
	}
	if !auth.VerifyPassword(req.Password, hash) || err != nil || user.Disabled {
		s.noteFailedLogin(r, req.Email, guesses)
		s.audit.Record(r.Context(), audit.Entry{
			ActorEmail:   strings.ToLower(strings.TrimSpace(req.Email)),
			ActorType:    "user",
			Action:       "auth.login_failed",
			ResourceType: "session",
			Outcome:      "failure",
			IPAddress:    audit.ClientIP(r),
			UserAgent:    r.UserAgent(),
		})
		writeError(w, http.StatusUnauthorized, "invalid_credentials", "Invalid email or password")
		return
	}
	s.loginGuesses.succeeded(ip)

	rawSess, sessHash, _, err := auth.GenerateToken("chs_", 32)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to create session")
		return
	}
	if err := s.store.CreateSession(r.Context(), user.ID, sessHash, audit.ClientIP(r), r.UserAgent(), s.cfg.SessionTTL); err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to store session")
		return
	}
	_ = s.store.TouchUserLogin(r.Context(), user.ID)
	s.setSessionCookie(w, rawSess)

	s.audit.Record(r.Context(), audit.Entry{
		ActorUserID:  &user.ID,
		ActorEmail:   user.Email,
		ActorType:    "user",
		Action:       "auth.login",
		ResourceType: "session",
		Outcome:      "success",
		IPAddress:    audit.ClientIP(r),
		UserAgent:    r.UserAgent(),
	})

	writeJSON(w, http.StatusOK, map[string]any{"user": user})
}

func (s *Server) handleAuthLogout(w http.ResponseWriter, r *http.Request) {
	if !auth.IsOriginAllowed(r, s.cfg.AllowedOrigins) {
		writeError(w, http.StatusForbidden, "origin_forbidden", "Request origin is not permitted")
		return
	}
	u, authed := s.currentUser(r)
	if c, err := r.Cookie(auth.SessionCookieName); err == nil && c.Value != "" {
		_ = s.store.DeleteSession(r.Context(), auth.HashToken(c.Value))
		s.CutEndedSessions(r.Context())
	}
	s.clearSessionCookie(w)
	if authed {
		s.audit.Record(r.Context(), audit.Entry{
			ActorUserID:  &u.ID,
			ActorEmail:   u.Email,
			ActorType:    "user",
			Action:       "auth.logout",
			ResourceType: "session",
			Outcome:      "success",
			IPAddress:    audit.ClientIP(r),
			UserAgent:    r.UserAgent(),
		})
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleAuthMe(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"user": userFromCtx(r)})
}

func (s *Server) handleListUsers(w http.ResponseWriter, r *http.Request) {
	users, err := s.store.ListUsers(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to list users")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"users": users})
}

func (s *Server) handleCapabilities(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"version":               s.cfg.Version,
		"env":                   s.cfg.Env,
		"heartbeat_interval_s":  int(s.cfg.HeartbeatInterval.Seconds()),
		"heartbeat_timeout_s":   int(s.cfg.HeartbeatTimeout.Seconds()),
		"wol_default_broadcast": s.cfg.WolBroadcast,
		"wol_default_port":      s.cfg.WolPort,
		"actions":               actions.All(),
		"modules":               extensions.Modules(),
		"metrics_retention_h":   int(s.cfg.MetricsRetention.Hours()),
		"history_ranges":        []string{"1h", "6h", "24h", "7d"},
	})
}

// ---------- Devices ----------

func (s *Server) handleListDevices(w http.ResponseWriter, r *http.Request) {
	devices, err := s.store.ListDevices(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to list devices")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"devices": devices})
}

func (s *Server) handleGetDevice(w http.ResponseWriter, r *http.Request) {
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
	metrics, _ := s.store.ListDeviceMetrics(r.Context(), id, 60)
	wakes, _ := s.store.ListWakeRequests(r.Context(), id, 20)
	acts, _ := s.store.ListDeviceActions(r.Context(), id, 25)
	logs := []model.AuditLog{}
	if mayReadAudit(r) {
		logs, _ = s.store.ListAuditLogs(r.Context(), id, "", 30)
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"device":        dev,
		"metrics":       metrics,
		"wake_requests": wakes,
		"actions":       acts,
		"audit_logs":    logs,
	})
}

// validAddresses checks the addresses of a device that a person enters, and
// trims them. They end up in commands and links that people open.
func validAddresses(w http.ResponseWriter, fields ...*string) bool {
	for _, f := range fields {
		if f == nil {
			continue
		}
		if *f = strings.TrimSpace(*f); *f != "" && net.ParseIP(*f) == nil {
			writeError(w, http.StatusBadRequest, "invalid_address", "Not an IP address: "+*f)
			return false
		}
	}
	return true
}

func (s *Server) handleCreateDevice(w http.ResponseWriter, r *http.Request) {
	u := userFromCtx(r)
	var req struct {
		Name             string           `json:"name"`
		Kind             string           `json:"kind"`
		Hostname         string           `json:"hostname"`
		OS               string           `json:"os"`
		CPUModel         string           `json:"cpu_model"`
		MemoryBytes      *int64           `json:"memory_bytes"`
		GPUModel         string           `json:"gpu_model"`
		MACAddress       string           `json:"mac_address"`
		BroadcastAddress string           `json:"broadcast_address"`
		WolPort          int              `json:"wol_port"`
		WolSupported     model.WolSupport `json:"wol_supported"`
		WolNote          string           `json:"wol_note"`
		TailscaleIP      string           `json:"tailscale_ip"`
		LANIP            string           `json:"lan_ip"`
		Notes            string           `json:"notes"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_body", "Invalid JSON payload")
		return
	}
	if strings.TrimSpace(req.Name) == "" {
		writeError(w, http.StatusBadRequest, "invalid_name", "Device name is required")
		return
	}
	mac := ""
	if strings.TrimSpace(req.MACAddress) != "" {
		_, norm, err := wol.ParseMAC(req.MACAddress)
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid_mac", err.Error())
			return
		}
		mac = norm
	}
	if req.Kind != "" && !slices.Contains([]string{"laptop", "desktop", "server", "computer"}, req.Kind) {
		writeError(w, http.StatusBadRequest, "invalid_kind", "Invalid device kind")
		return
	}
	if !validAddresses(w, &req.TailscaleIP, &req.LANIP, &req.BroadcastAddress) {
		return
	}
	dev, err := s.store.CreateDevice(r.Context(), store.CreateDeviceInput{
		Name:             req.Name,
		Kind:             req.Kind,
		Hostname:         req.Hostname,
		OS:               req.OS,
		CPUModel:         req.CPUModel,
		MemoryBytes:      req.MemoryBytes,
		GPUModel:         req.GPUModel,
		MACAddress:       mac,
		BroadcastAddress: req.BroadcastAddress,
		WolPort:          req.WolPort,
		WolSupported:     req.WolSupported,
		WolNote:          req.WolNote,
		TailscaleIP:      req.TailscaleIP,
		LANIP:            req.LANIP,
		Notes:            req.Notes,
		IsDemo:           false,
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to create device")
		return
	}

	s.hub.Broadcast("device.updated", dev)
	s.audit.Record(r.Context(), audit.Entry{
		ActorUserID:  &u.ID,
		ActorEmail:   u.Email,
		ActorType:    "user",
		DeviceID:     &dev.ID,
		Action:       "device.created",
		ResourceType: "device",
		ResourceID:   dev.ID,
		Outcome:      "success",
		IPAddress:    audit.ClientIP(r),
		UserAgent:    r.UserAgent(),
		Details:      map[string]any{"name": dev.Name},
	})
	writeJSON(w, http.StatusCreated, map[string]any{"device": dev})
}

func (s *Server) handleUpdateDevice(w http.ResponseWriter, r *http.Request) {
	u := userFromCtx(r)
	id := r.PathValue("id")
	var req struct {
		Name             *string           `json:"name"`
		Kind             *string           `json:"kind"`
		Hostname         *string           `json:"hostname"`
		OS               *string           `json:"os"`
		CPUModel         *string           `json:"cpu_model"`
		MemoryBytes      *int64            `json:"memory_bytes"`
		GPUModel         *string           `json:"gpu_model"`
		MACAddress       *string           `json:"mac_address"`
		BroadcastAddress *string           `json:"broadcast_address"`
		WolPort          *int              `json:"wol_port"`
		WolSupported     *model.WolSupport `json:"wol_supported"`
		WolNote          *string           `json:"wol_note"`
		TailscaleIP      *string           `json:"tailscale_ip"`
		LANIP            *string           `json:"lan_ip"`
		Notes            *string           `json:"notes"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_body", "Invalid JSON payload")
		return
	}
	if req.MACAddress != nil && strings.TrimSpace(*req.MACAddress) != "" {
		_, norm, err := wol.ParseMAC(*req.MACAddress)
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid_mac", err.Error())
			return
		}
		req.MACAddress = &norm
	}
	if req.Kind != nil && !slices.Contains([]string{"laptop", "desktop", "server", "computer"}, *req.Kind) {
		writeError(w, http.StatusBadRequest, "invalid_kind", "Invalid device kind")
		return
	}
	if !validAddresses(w, req.TailscaleIP, req.LANIP, req.BroadcastAddress) {
		return
	}
	dev, err := s.store.UpdateDevice(r.Context(), id, store.UpdateDeviceInput{
		Name:             req.Name,
		Kind:             req.Kind,
		Hostname:         req.Hostname,
		OS:               req.OS,
		CPUModel:         req.CPUModel,
		MemoryBytes:      req.MemoryBytes,
		GPUModel:         req.GPUModel,
		MACAddress:       req.MACAddress,
		BroadcastAddress: req.BroadcastAddress,
		WolPort:          req.WolPort,
		WolSupported:     req.WolSupported,
		WolNote:          req.WolNote,
		TailscaleIP:      req.TailscaleIP,
		LANIP:            req.LANIP,
		Notes:            req.Notes,
	})
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "not_found", "Device not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to update device")
		return
	}

	s.hub.Broadcast("device.updated", dev)
	s.audit.Record(r.Context(), audit.Entry{
		ActorUserID:  &u.ID,
		ActorEmail:   u.Email,
		ActorType:    "user",
		DeviceID:     &dev.ID,
		Action:       "device.updated",
		ResourceType: "device",
		ResourceID:   dev.ID,
		Outcome:      "success",
		IPAddress:    audit.ClientIP(r),
		UserAgent:    r.UserAgent(),
	})
	writeJSON(w, http.StatusOK, map[string]any{"device": dev})
}

func (s *Server) handleDeleteDevice(w http.ResponseWriter, r *http.Request) {
	u := userFromCtx(r)
	id := r.PathValue("id")
	var req struct {
		Confirm bool `json:"confirm"`
	}
	if r.ContentLength > 0 {
		if err := decodeJSON(r, &req); err != nil {
			writeError(w, http.StatusBadRequest, "invalid_body", "Invalid JSON payload")
			return
		}
	} else if r.URL.Query().Get("confirm") == "true" {
		req.Confirm = true
	}
	if !req.Confirm {
		writeError(w, http.StatusBadRequest, "confirmation_required", "Deleting a device requires confirm=true")
		return
	}
	dev, err := s.store.GetDevice(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "not_found", "Device not found")
		return
	}
	s.hub.RevokeAndDisconnect(id)
	s.hub.RevokeAndDisconnect(hub.WorkloadSlot(id))
	s.tunnels.CloseDevice(id)
	if err := s.store.DeleteDevice(r.Context(), id); err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to delete device")
		return
	}
	s.energy.Forget(id)
	s.hub.Broadcast("device.deleted", map[string]string{"id": id})
	s.audit.Record(r.Context(), audit.Entry{
		ActorUserID:  &u.ID,
		ActorEmail:   u.Email,
		ActorType:    "user",
		Action:       "device.deleted",
		ResourceType: "device",
		ResourceID:   id,
		Outcome:      "success",
		IPAddress:    audit.ClientIP(r),
		UserAgent:    r.UserAgent(),
		Details:      map[string]any{"name": dev.Name, "was_demo": dev.IsDemo},
	})
	w.WriteHeader(http.StatusNoContent)
}

// ---------- Wake-on-LAN ----------

func (s *Server) handleWakeDevice(w http.ResponseWriter, r *http.Request) {
	u := userFromCtx(r)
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
	res, err := s.wakes().Wake(r.Context(), dev, &u.ID, u.Email)
	switch {
	case errors.Is(err, wake.ErrDemo):
		writeError(w, http.StatusUnprocessableEntity, "demo_device", err.Error())
		return
	case errors.Is(err, wake.ErrNoMAC):
		writeError(w, http.StatusUnprocessableEntity, "missing_mac", err.Error())
		return
	}
	entry := audit.Entry{
		ActorUserID: &u.ID, ActorEmail: u.Email, ActorType: actorTypeFromCtx(r), DeviceID: &dev.ID,
		Action: "device.wake", ResourceType: "wake_request", ResourceID: res.Request.ID, Outcome: "success",
		IPAddress: audit.ClientIP(r), UserAgent: r.UserAgent(),
		Details: map[string]any{"mac": res.Request.MACAddress, "broadcasts": res.Broadcasts, "relays": res.Relays, "port": res.Request.Port},
	}
	if err != nil {
		entry.Outcome = "failure"
		entry.Details = map[string]any{"error": err.Error()}
		s.audit.Record(r.Context(), entry)
		writeError(w, http.StatusBadGateway, "wol_send_failed", err.Error())
		return
	}
	s.audit.Record(r.Context(), entry)

	writeJSON(w, http.StatusAccepted, map[string]any{
		"wake_request": res.Request,
		"relays":       res.Relays,
		"message":      "Magic packet sent. Waiting for the device agent to reconnect — packet dispatch does not confirm the device woke.",
	})
}

func (s *Server) wakes() *wake.Dispatcher {
	return &wake.Dispatcher{Store: s.store, Hub: s.hub, Sender: s.wol, Broadcast: s.cfg.WolBroadcast, Port: s.cfg.WolPort}
}

func (s *Server) handleWakeDiagnostics(w http.ResponseWriter, r *http.Request) {
	dev, err := s.store.GetDevice(r.Context(), r.PathValue("id"))
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "not_found", "Device not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to load device")
		return
	}
	history, err := s.store.ListWakeRequests(r.Context(), dev.ID, 20)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to load wake history")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"checks": s.wakes().Diagnose(r.Context(), dev, history)})
}

// ---------- Predefined Device Actions ----------

func (s *Server) handleDeviceAction(w http.ResponseWriter, r *http.Request) {
	u := userFromCtx(r)
	id := r.PathValue("id")
	var req struct {
		ActionType string                 `json:"action_type"`
		Confirm    bool                   `json:"confirm"`
		Password   string                 `json:"password"`
		Params     *actions.ServiceParams `json:"params"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_body", "Invalid JSON payload")
		return
	}
	def, ok := actions.Lookup(req.ActionType)
	if !ok {
		writeError(w, http.StatusBadRequest, "action_not_allowed", "Action is not in the predefined allowlist")
		return
	}
	if !u.Role.Allows(def.MinRole) {
		s.audit.Record(r.Context(), audit.Entry{
			ActorUserID:  &u.ID,
			ActorEmail:   u.Email,
			ActorType:    "user",
			DeviceID:     &id,
			Action:       "device.action." + def.ID,
			ResourceType: "device",
			ResourceID:   id,
			Outcome:      "denied",
			IPAddress:    audit.ClientIP(r),
			UserAgent:    r.UserAgent(),
			Details:      map[string]any{"required_role": string(def.MinRole)},
		})
		writeError(w, http.StatusForbidden, "forbidden", "Action requires "+string(def.MinRole)+" role")
		return
	}
	if !s.allowed(w, r, u, id, actionPermission(def.ID)) {
		return
	}
	// Installing software stays a human decision.
	if def.ID == "update_agent" && actorTypeFromCtx(r) != "user" {
		writeError(w, http.StatusForbidden, "session_required", "Agent updates require a signed-in admin, not an API token")
		return
	}
	if def.RequiresPassword && actorTypeFromCtx(r) != "user" {
		writeError(w, http.StatusForbidden, "session_required", "This action requires a signed-in admin, not an API token")
		return
	}
	if def.RequiresConfirm && !req.Confirm {
		writeError(w, http.StatusBadRequest, "confirmation_required", "This action requires explicit confirmation (confirm=true)")
		return
	}

	dev, err := s.store.GetDevice(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "not_found", "Device not found")
		return
	}
	if dev.IsDemo {
		writeError(w, http.StatusUnprocessableEntity, "demo_device", "Device actions are disabled for demo devices.")
		return
	}
	if !s.hub.IsAgentConnected(dev.ID) {
		writeError(w, http.StatusConflict, "device_offline", "Device agent is currently offline")
		return
	}
	// Defense in depth: only dispatch what this specific agent advertises. The agent
	// re-checks its own allowlist, but the control plane never asks for more.
	if def.ID != "ping_agent" && !slices.Contains(dev.Capabilities.Actions, def.ID) {
		msg := "The connected agent does not offer '" + def.ID + "' (power actions require --allow-power-actions, and some are unavailable on this hardware, e.g. S3 sleep on Modern Standby PCs)"
		if def.ServiceAction {
			msg = "The connected agent does not allow service control (start it with --allow-service-control)"
		}
		if def.ID == "update_agent" {
			msg = "The connected agent does not allow self-update (configure it with --allow-self-update=true --update-key=…)"
		}
		if def.ID == "unlock_screen" {
			msg = "The connected agent does not allow unlocking (Linux only, configure it with --allow-unlock)"
		}
		writeError(w, http.StatusConflict, "action_unsupported", msg)
		return
	}
	if def.RequiresPassword {
		_, hash, err := s.store.GetUserByEmail(r.Context(), u.Email)
		if err != nil || !s.passwordAttempt(u.ID, func() bool { return auth.VerifyPassword(req.Password, hash) }) {
			s.auditRemote(r, dev, "device.action."+def.ID, "denied", map[string]any{"reason": "password"})
			writeError(w, http.StatusForbidden, "password_required", "Wrong password, or too many attempts. Wait a few minutes.")
			return
		}
	}

	var params json.RawMessage
	var auditDetails map[string]any
	if def.ID == "update_agent" {
		rel, ok := releases.Load(s.cfg.ReleaseDir)
		if !ok || !slices.Contains(rel.Platforms(), dev.OS+"-"+dev.Arch) || !releases.Newer(rel.Version, dev.AgentVersion) {
			writeError(w, http.StatusConflict, "no_update", "No newer agent release is published for this device")
			return
		}
		if busy, err := s.store.HasInFlightAction(r.Context(), dev.ID, def.ID); err != nil || busy {
			writeError(w, http.StatusConflict, "update_in_progress", "An update is already in progress on this device")
			return
		}
		auditDetails = map[string]any{"from_version": dev.AgentVersion, "to_version": rel.Version}
	}
	if def.ServiceAction {
		if req.Params == nil {
			writeError(w, http.StatusBadRequest, "invalid_params", "Service actions require params {service, target}")
			return
		}
		p := *req.Params
		if err := actions.ValidateServiceParams(def.ID, p); err != nil {
			writeError(w, http.StatusBadRequest, "invalid_params", err.Error())
			return
		}
		label, err := checkServiceTarget(dev, def, p)
		if err != nil {
			writeError(w, http.StatusConflict, "service_control_unavailable", err.Error())
			return
		}
		params, _ = json.Marshal(p)
		auditDetails = map[string]any{"service": p.Service, "target": p.Target, "target_label": label}
		if def.ID == "service_stop" {
			_ = s.store.SetWatch(r.Context(), dev.ID, p.Service, p.Target, false)
		}
	} else if req.Params != nil {
		writeError(w, http.StatusBadRequest, "invalid_params", "This action takes no params")
		return
	}

	created, err := s.store.CreateDeviceAction(r.Context(), model.DeviceAction{
		DeviceID:          dev.ID,
		ActionType:        def.ID,
		RequestedByUserID: &u.ID,
		RequestedByEmail:  u.Email,
		Params:            params,
		Status:            "dispatched",
		Message:           "Dispatched to agent",
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to record action")
		return
	}
	s.hub.Broadcast("action.updated", created)

	s.audit.Record(r.Context(), audit.Entry{
		ActorUserID:  &u.ID,
		ActorEmail:   u.Email,
		ActorType:    actorTypeFromCtx(r),
		DeviceID:     &dev.ID,
		Action:       "device.action." + def.ID,
		ResourceType: "device_action",
		ResourceID:   created.ID,
		Outcome:      "success",
		IPAddress:    audit.ClientIP(r),
		UserAgent:    r.UserAgent(),
		Details:      auditDetails,
	})

	// Special synchronous round-trip for ping_agent
	if def.ID == "ping_agent" {
		rtt, err := s.hub.PingAgent(r.Context(), dev.ID, created.ID, 5*time.Second)
		if err != nil {
			completed, _ := s.store.CompleteDeviceAction(r.Context(), created.ID, "timeout", err.Error(), nil)
			s.hub.Broadcast("action.updated", completed)
			writeJSON(w, http.StatusGatewayTimeout, map[string]any{"action": completed})
			return
		}
		ms := rtt.Milliseconds()
		completed, _ := s.store.CompleteDeviceAction(r.Context(), created.ID, "succeeded", "Pong received in "+strconv.FormatInt(ms, 10)+" ms", &ms)
		s.hub.Broadcast("action.updated", completed)
		writeJSON(w, http.StatusOK, map[string]any{"action": completed})
		return
	}

	sendParams := json.RawMessage(`{}`)
	if len(params) > 0 {
		sendParams = params
	}
	if err := s.hub.SendToAgent(r.Context(), dev.ID, map[string]any{
		"type":      "action_request",
		"id":        created.ID,
		"timestamp": time.Now().UTC(),
		"payload": map[string]any{
			"action_id":   created.ID,
			"action_type": def.ID,
			"params":      sendParams,
		},
	}); err != nil {
		completed, _ := s.store.CompleteDeviceAction(r.Context(), created.ID, "failed", err.Error(), nil)
		s.hub.Broadcast("action.updated", completed)
		writeError(w, http.StatusConflict, "dispatch_failed", err.Error())
		return
	}

	writeJSON(w, http.StatusAccepted, map[string]any{"action": created})
}

func (s *Server) handleRevokeAgent(w http.ResponseWriter, r *http.Request) {
	u := userFromCtx(r)
	id := r.PathValue("id")
	var req struct {
		Confirm bool `json:"confirm"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_body", "Invalid JSON payload")
		return
	}
	if !req.Confirm {
		writeError(w, http.StatusBadRequest, "confirmation_required", "Revoking agent credentials requires confirm=true")
		return
	}
	s.hub.RevokeAndDisconnect(id)
	s.hub.RevokeAndDisconnect(hub.WorkloadSlot(id))
	s.tunnels.CloseDevice(id)
	// Whoever does not trust the device any more means both of its identities.
	if err := s.store.RevokeWorkloadAccount(r.Context(), id); err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to revoke agent")
		return
	}
	dev, err := s.store.RevokeDeviceAgent(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "not_found", "Device not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to revoke agent")
		return
	}
	s.hub.Broadcast("device.updated", dev)
	s.audit.Record(r.Context(), audit.Entry{
		ActorUserID:  &u.ID,
		ActorEmail:   u.Email,
		ActorType:    "user",
		DeviceID:     &dev.ID,
		Action:       "agent.revoked",
		ResourceType: "device",
		ResourceID:   dev.ID,
		Outcome:      "success",
		IPAddress:    audit.ClientIP(r),
		UserAgent:    r.UserAgent(),
	})
	writeJSON(w, http.StatusOK, map[string]any{"device": dev})
}

// ---------- Enrollment Tokens ----------

func (s *Server) handleListEnrollmentTokens(w http.ResponseWriter, r *http.Request) {
	tokens, err := s.store.ListEnrollmentTokens(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to list enrollment tokens")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"tokens": tokens})
}

func (s *Server) handleCreateEnrollmentToken(w http.ResponseWriter, r *http.Request) {
	u := userFromCtx(r)
	var req struct {
		Label            string  `json:"label"`
		DeviceID         *string `json:"device_id"`
		ExpiresInMinutes int     `json:"expires_in_minutes"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_body", "Invalid JSON payload")
		return
	}
	mins := req.ExpiresInMinutes
	if mins <= 0 {
		mins = 15
	}
	if mins > 1440 {
		mins = 1440
	}
	if req.DeviceID != nil && strings.TrimSpace(*req.DeviceID) != "" {
		if _, err := s.store.GetDevice(r.Context(), *req.DeviceID); err != nil {
			writeError(w, http.StatusNotFound, "device_not_found", "Target device not found")
			return
		}
		if !s.allowed(w, r, u, *req.DeviceID, model.PermManage) {
			return
		}
	} else {
		req.DeviceID = nil
	}

	tok, raw, err := s.store.CreateEnrollmentToken(r.Context(), req.Label, req.DeviceID, u.ID, time.Duration(mins)*time.Minute)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to create enrollment token")
		return
	}
	s.audit.Record(r.Context(), audit.Entry{
		ActorUserID:  &u.ID,
		ActorEmail:   u.Email,
		ActorType:    "user",
		DeviceID:     req.DeviceID,
		Action:       "enrollment_token.created",
		ResourceType: "enrollment_token",
		ResourceID:   tok.ID,
		Outcome:      "success",
		IPAddress:    audit.ClientIP(r),
		UserAgent:    r.UserAgent(),
		Details:      map[string]any{"label": tok.Label, "expires_in_minutes": mins, "prefix": tok.TokenPrefix},
	})
	writeJSON(w, http.StatusCreated, map[string]any{
		"enrollment_token": tok,
		"token":            raw,
	})
}

func (s *Server) handleRevokeEnrollmentToken(w http.ResponseWriter, r *http.Request) {
	u := userFromCtx(r)
	id := r.PathValue("id")
	if err := s.store.RevokeEnrollmentToken(r.Context(), id); errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "not_found", "Active enrollment token not found")
		return
	} else if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to revoke token")
		return
	}
	s.audit.Record(r.Context(), audit.Entry{
		ActorUserID:  &u.ID,
		ActorEmail:   u.Email,
		ActorType:    "user",
		Action:       "enrollment_token.revoked",
		ResourceType: "enrollment_token",
		ResourceID:   id,
		Outcome:      "success",
		IPAddress:    audit.ClientIP(r),
		UserAgent:    r.UserAgent(),
	})
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleAgentEnroll(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Token        string                   `json:"token"`
		DeviceName   string                   `json:"device_name"`
		Hostname     string                   `json:"hostname"`
		OS           string                   `json:"os"`
		OSVersion    string                   `json:"os_version"`
		Arch         string                   `json:"arch"`
		CPUModel     string                   `json:"cpu_model"`
		CPUCores     *int                     `json:"cpu_cores"`
		MemoryBytes  *int64                   `json:"memory_bytes"`
		MACAddress   string                   `json:"mac_address"`
		FormFactor   string                   `json:"form_factor"`
		AgentVersion string                   `json:"agent_version"`
		Capabilities model.DeviceCapabilities `json:"capabilities"`
		MachineID    string                   `json:"machine_id"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_body", "Invalid JSON payload")
		return
	}
	if req.FormFactor != "laptop" && req.FormFactor != "desktop" {
		req.FormFactor = ""
	}
	if strings.TrimSpace(req.Token) == "" {
		writeError(w, http.StatusUnauthorized, "missing_token", "Enrollment token is required")
		return
	}
	mac := ""
	if strings.TrimSpace(req.MACAddress) != "" {
		if _, norm, err := wol.ParseMAC(req.MACAddress); err == nil {
			mac = norm
		}
	}
	dev, agentToken, err := s.store.ConsumeEnrollmentAndIssueAgentToken(r.Context(), store.EnrollAgentInput{
		EnrollmentToken: req.Token,
		DeviceName:      req.DeviceName,
		Hostname:        req.Hostname,
		OS:              req.OS,
		OSVersion:       req.OSVersion,
		Arch:            req.Arch,
		CPUModel:        req.CPUModel,
		CPUCores:        req.CPUCores,
		MemoryBytes:     req.MemoryBytes,
		MACAddress:      mac,
		FormFactor:      req.FormFactor,
		AgentVersion:    req.AgentVersion,
		Capabilities:    req.Capabilities,
		MachineID:       req.MachineID,
	})
	if errors.Is(err, store.ErrInvalidToken) {
		s.audit.Record(r.Context(), audit.Entry{
			ActorType:    "agent",
			Action:       "agent.enroll_failed",
			ResourceType: "enrollment_token",
			Outcome:      "denied",
			IPAddress:    audit.ClientIP(r),
			UserAgent:    r.UserAgent(),
			Details:      map[string]any{"hostname": req.Hostname, "reason": "invalid_or_expired_token"},
		})
		writeError(w, http.StatusUnauthorized, "invalid_token", "Enrollment token is invalid, expired, or already used")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to enroll agent")
		return
	}

	s.hub.Broadcast("device.updated", dev)
	s.audit.Record(r.Context(), audit.Entry{
		ActorType:    "agent",
		ActorEmail:   dev.Name,
		DeviceID:     &dev.ID,
		Action:       "agent.enrolled",
		ResourceType: "device",
		ResourceID:   dev.ID,
		Outcome:      "success",
		IPAddress:    audit.ClientIP(r),
		UserAgent:    r.UserAgent(),
		Details:      map[string]any{"os": dev.OS, "arch": dev.Arch, "agent_version": dev.AgentVersion, "token_prefix": dev.AgentTokenPrefix},
	})

	writeJSON(w, http.StatusCreated, map[string]any{
		"device_id":                  dev.ID,
		"device_name":                dev.Name,
		"agent_token":                agentToken,
		"heartbeat_interval_seconds": int(s.cfg.HeartbeatInterval.Seconds()),
	})
}

// ---------- WebSockets ----------

func (s *Server) handleAgentWS(w http.ResponseWriter, r *http.Request) {
	authHeader := strings.TrimSpace(r.Header.Get("Authorization"))
	if !strings.HasPrefix(authHeader, "Bearer ") {
		writeError(w, http.StatusUnauthorized, "missing_bearer", "Agent bearer token required")
		return
	}
	rawToken := strings.TrimSpace(strings.TrimPrefix(authHeader, "Bearer "))
	if rawToken == "" {
		writeError(w, http.StatusUnauthorized, "missing_bearer", "Agent bearer token required")
		return
	}
	dev, err := s.store.GetDeviceByAgentTokenHash(r.Context(), auth.HashToken(rawToken))
	if err != nil {
		s.audit.Record(r.Context(), audit.Entry{
			ActorType:    "agent",
			Action:       "agent.auth_failed",
			ResourceType: "agent_ws",
			Outcome:      "denied",
			IPAddress:    audit.ClientIP(r),
			UserAgent:    r.UserAgent(),
		})
		writeError(w, http.StatusUnauthorized, "invalid_agent_token", "Invalid or revoked agent token")
		return
	}

	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		InsecureSkipVerify: true, // Non-browser Bearer-authenticated agent endpoint
	})
	if err != nil {
		s.logger.Warn("agent websocket accept failed", "device_id", dev.ID, "error", err)
		return
	}
	conn.SetReadLimit(8 << 20) // 8 MiB (supports 5 MiB base64 file transfers)

	ac := s.hub.RegisterAgent(dev.ID, conn)
	s.logger.Info("agent connected", "device_id", dev.ID, "device_name", dev.Name)

	// Mark online and resolve any pending Wake-on-LAN requests.
	_ = s.store.SetDeviceStatus(r.Context(), dev.ID, model.StatusOnline, true)
	if resolved, err := s.store.ResolvePendingWakeRequests(r.Context(), dev.ID); err == nil {
		for _, wr := range resolved {
			s.hub.Broadcast("wake.updated", wr)
			s.audit.Record(r.Context(), audit.Entry{
				ActorType:    "agent",
				ActorEmail:   dev.Name,
				DeviceID:     &dev.ID,
				Action:       "device.wake_reconnected",
				ResourceType: "wake_request",
				ResourceID:   wr.ID,
				Outcome:      "success",
			})
		}
	}
	if updated, err := s.store.GetDevice(r.Context(), dev.ID); err == nil {
		s.hub.Broadcast("device.updated", updated)
	}
	s.audit.Record(r.Context(), audit.Entry{
		ActorType:    "agent",
		ActorEmail:   dev.Name,
		DeviceID:     &dev.ID,
		Action:       "agent.connected",
		ResourceType: "device",
		ResourceID:   dev.ID,
		Outcome:      "success",
		IPAddress:    audit.ClientIP(r),
	})

	_ = s.hub.SendToAgent(r.Context(), dev.ID, map[string]any{
		"type":      "welcome",
		"timestamp": time.Now().UTC(),
		"payload": map[string]any{
			"device_id":                  dev.ID,
			"heartbeat_interval_seconds": int(s.cfg.HeartbeatInterval.Seconds()),
			"server_version":             s.cfg.Version,
		},
	})
	s.workflows.DeviceConnected(context.WithoutCancel(r.Context()), dev.ID)
	s.security.wake(dev.ID)

	prepareSleep := false
	defer func() {
		_ = conn.Close(websocket.StatusNormalClosure, "closing")
		if s.hub.UnregisterAgent(ac) {
			nextStatus := model.StatusOffline
			if prepareSleep {
				nextStatus = model.StatusSleeping
			}
			_ = s.store.SetDeviceStatus(context.Background(), dev.ID, nextStatus, false)
			s.workflows.DeviceDisconnected(dev.ID)
			if updated, err := s.store.GetDevice(context.Background(), dev.ID); err == nil {
				s.hub.Broadcast("device.updated", updated)
			}
			s.audit.Record(context.Background(), audit.Entry{
				ActorType:    "agent",
				ActorEmail:   dev.Name,
				DeviceID:     &dev.ID,
				Action:       "agent.disconnected",
				ResourceType: "device",
				ResourceID:   dev.ID,
				Outcome:      "success",
				Details:      map[string]any{"next_status": string(nextStatus)},
			})
			s.logger.Info("agent disconnected", "device_id", dev.ID, "next_status", nextStatus)
		}
	}()

	connCtx, connCancel := context.WithCancel(r.Context())
	defer connCancel()
	go hub.Keepalive(connCtx, conn, connCancel)

	portsSynced := false // since this connection, with what the owner allows now
	for {
		_, data, err := conn.Read(connCtx)
		if err != nil {
			return
		}
		var env model.AgentEnvelope
		if err := json.Unmarshal(data, &env); err != nil {
			s.logger.Warn("invalid agent frame", "device_id", dev.ID, "error", err)
			continue
		}
		switch env.Type {
		case "heartbeat":
			var hb model.HeartbeatPayload
			if err := json.Unmarshal(env.Payload, &hb); err != nil {
				s.logger.Warn("invalid heartbeat payload", "device_id", dev.ID, "error", err)
				continue
			}
			hb.Draw = s.energy.Heartbeat(r.Context(), dev.ID, hb)
			updated, err := s.store.RecordHeartbeat(r.Context(), dev.ID, hb)
			if err != nil {
				s.logger.Error("failed to record heartbeat", "device_id", dev.ID, "error", err)
				continue
			}
			s.hub.Broadcast("device.updated", updated)
			if !portsSynced {
				portsSynced = true
				go s.openWorkloadPorts(context.WithoutCancel(r.Context()), dev.ID)
			}
			if c := updated.Capabilities.CI; c != nil {
				s.ci.Reconcile(r.Context(), updated.ID, c.Running)
			}
			s.dispatchQueuedUpdate(r.Context(), updated)
			s.restoreWatched(r.Context(), updated)
			s.workflows.ObserveHeartbeat(context.WithoutCancel(r.Context()), updated)

		case "pauses":
			var p struct {
				Pauses []store.Pause `json:"pauses"`
			}
			err := json.Unmarshal(env.Payload, &p)
			if err == nil {
				err = s.store.SavePauses(r.Context(), dev.ID, p.Pauses)
			}
			if err != nil {
				s.logger.Warn("ignored reported pauses", "device_id", dev.ID, "error", err)
			}

		case "ci_status":
			var p struct {
				Name    string `json:"name"`
				State   string `json:"state"`
				Message string `json:"message"`
			}
			if json.Unmarshal(env.Payload, &p) == nil {
				s.ci.Status(r.Context(), dev.ID, p.Name, p.State, p.Message)
			}

		case "ci_log":
			var p struct {
				Name  string   `json:"name"`
				Lines []string `json:"lines"`
			}
			if json.Unmarshal(env.Payload, &p) == nil {
				s.ci.Log(r.Context(), dev.ID, p.Name, p.Lines)
			}

		case "info_response":
			s.hub.ResolveInfo(dev.ID, env.ID, env.Payload)

		case "action_progress":
			var p struct {
				ActionID string `json:"action_id"`
				Message  string `json:"message"`
			}
			if json.Unmarshal(env.Payload, &p) != nil || len(p.Message) > 200 {
				continue
			}
			if s.store.ProgressAction(r.Context(), dev.ID, p.ActionID, p.Message) == nil {
				if a, err := s.store.GetDeviceAction(r.Context(), p.ActionID); err == nil {
					s.hub.Broadcast("action.updated", a)
				}
			}

		case "pong":
			if env.ID != "" {
				s.hub.ResolvePong(env.ID)
			}

		case "file_response":
			if env.ID != "" {
				var resp model.FileResponsePayload
				if err := json.Unmarshal(env.Payload, &resp); err == nil {
					s.hub.ResolveFileResponse(dev.ID, env.ID, resp)
				}
			}

		case "prepare_sleep":
			prepareSleep = true

		case "action_result":
			var res model.ActionResultPayload
			if err := json.Unmarshal(env.Payload, &res); err != nil {
				continue
			}
			status := res.Status
			if !slices.Contains([]string{"succeeded", "failed", "unsupported"}, status) {
				status = "failed"
			}
			dur := res.DurationMs
			// Scoped to this agent's device and to in-flight actions only.
			completed, err := s.store.CompleteAgentAction(r.Context(), dev.ID, res.ActionID, status, res.Message, &dur)
			if err != nil {
				s.logger.Warn("ignored action result", "device_id", dev.ID, "action_id", res.ActionID, "error", err)
				continue
			}
			s.hub.Broadcast("action.updated", completed)
		}
	}
}

func (s *Server) handleEventsWS(w http.ResponseWriter, r *http.Request) {
	if !auth.IsOriginAllowed(r, s.cfg.AllowedOrigins) {
		writeError(w, http.StatusForbidden, "origin_forbidden", "Origin not allowed")
		return
	}
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		InsecureSkipVerify: true, // Validated above via IsOriginAllowed
	})
	if err != nil {
		return
	}
	defer conn.Close(websocket.StatusNormalClosure, "closing")

	ch, unsub := s.hub.Subscribe()
	defer unsub()

	ctx, cancel := s.track(r, userFromCtx(r), "", "", model.RoleViewer)
	defer cancel()

	// Drain reader to detect client disconnect promptly.
	go func() {
		defer cancel()
		for {
			if _, _, err := conn.Read(ctx); err != nil {
				return
			}
		}
	}()

	pingTicker := time.NewTicker(25 * time.Second)
	defer pingTicker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case msg, ok := <-ch:
			if !ok {
				return
			}
			writeCtx, wcancel := context.WithTimeout(ctx, 5*time.Second)
			err := conn.Write(writeCtx, websocket.MessageText, msg)
			wcancel()
			if err != nil {
				return
			}
		case <-pingTicker.C:
			writeCtx, wcancel := context.WithTimeout(ctx, 5*time.Second)
			err := conn.Ping(writeCtx)
			wcancel()
			if err != nil {
				return
			}
		}
	}
}

// ---------- Audit & History ----------

func (s *Server) handleListAuditLogs(w http.ResponseWriter, r *http.Request) {
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	logs, err := s.store.ListAuditLogs(r.Context(), r.URL.Query().Get("device_id"), r.URL.Query().Get("action"), limit)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to load audit logs")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"audit_logs": logs})
}

func (s *Server) handleListWakeRequests(w http.ResponseWriter, r *http.Request) {
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	items, err := s.store.ListWakeRequests(r.Context(), r.URL.Query().Get("device_id"), limit)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to load wake requests")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"wake_requests": items})
}

func (s *Server) handleListActions(w http.ResponseWriter, r *http.Request) {
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	items, err := s.store.ListDeviceActions(r.Context(), r.URL.Query().Get("device_id"), limit)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to load actions")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"actions": items})
}

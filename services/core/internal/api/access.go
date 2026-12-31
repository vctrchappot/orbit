package api

// Access rules narrow what a role or a person may do, on one device or on all.
// They are checked in one place for every endpoint, and again when a workflow
// runs, so that no way leads around them.

import (
	"context"
	"errors"
	"maps"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/vctr/compute-hub/services/core/internal/actions"
	"github.com/vctr/compute-hub/services/core/internal/audit"
	"github.com/vctr/compute-hub/services/core/internal/auth"
	"github.com/vctr/compute-hub/services/core/internal/model"
	"github.com/vctr/compute-hub/services/core/internal/store"
	"github.com/vctr/compute-hub/services/core/internal/workflows"
)

// routePermissions names the permission of endpoints whose path has the device.
// Endpoints that decide by their body call allowed() themselves.
var routePermissions = map[string]string{
	"POST /api/v1/devices/{id}/wake":                model.PermPower,
	"GET /api/v1/devices/{id}/terminal/ws":          model.PermTerminal,
	"GET /api/v1/devices/{id}/vnc/ws":               model.PermRemoteDesktop,
	"GET /api/v1/devices/{id}/screen-lock":          model.PermRemoteDesktop,
	"GET /api/v1/devices/{id}/remote-desktop":       model.PermRemoteDesktop,
	"GET /api/v1/devices/{id}/forward/ws":           model.PermPorts,
	"POST /api/v1/devices/{id}/tunnels":             model.PermPorts,
	"GET /api/v1/devices/{id}/files":                model.PermFiles,
	"GET /api/v1/devices/{id}/files/content":        model.PermFiles,
	"GET /api/v1/devices/{id}/files/download":       model.PermFiles,
	"POST /api/v1/devices/{id}/files/upload":        model.PermFilesWrite,
	"PUT /api/v1/devices/{id}/files/stream":         model.PermFilesWrite,
	"PUT /api/v1/devices/{id}/watches":              model.PermServices,
	"PATCH /api/v1/devices/{id}":                    model.PermManage,
	"DELETE /api/v1/devices/{id}":                   model.PermManage,
	"PUT /api/v1/devices/{id}/labels":               model.PermManage,
	"POST /api/v1/devices/{id}/revoke-agent":        model.PermManage,
	"PUT /api/v1/devices/{id}/energy":               model.PermManage,
	"POST /api/v1/devices/{id}/energy/test":         model.PermManage,
	"GET /api/v1/devices/{id}/agent-logs":           model.PermManage,
	"PUT /api/v1/ci/nodes/{id}":                     model.PermManage,
	"DELETE /api/v1/system/updates/agents/{id}":     model.PermManage,
	"GET /api/v1/devices/{id}/security":             model.PermSecurity,
	"POST /api/v1/devices/{id}/security/scan":       model.PermSecurity,
	"POST /api/v1/devices/{id}/security/plan":       model.PermSecurity,
	"POST /api/v1/devices/{id}/security/changes":    model.PermSecurity,
	"POST /api/v1/devices/{id}/security/helper/off": model.PermSecurity,

	"POST /api/v1/devices/{id}/workloads/setup":           model.PermManage,
	"POST /api/v1/devices/{id}/workloads/revoke":          model.PermManage,
	"POST /api/v1/devices/{id}/workloads":                 model.PermManage,
	"POST /api/v1/devices/{id}/workloads/image":           model.PermManage,
	"POST /api/v1/devices/{id}/workloads/own":             model.PermManage,
	"GET /api/v1/devices/{id}/workloads/{workload}":       model.PermManage,
	"PUT /api/v1/devices/{id}/workloads/{workload}":       model.PermManage,
	"DELETE /api/v1/devices/{id}/workloads/{workload}":    model.PermManage,
	"PUT /api/v1/devices/{id}/workloads/{workload}/state": model.PermServices,
	"GET /api/v1/devices/{id}/workloads/{workload}/logs":  model.PermServices,

	"GET /api/v1/devices/{id}/workloads/{workload}/backups":                   model.PermServices,
	"PUT /api/v1/devices/{id}/workloads/{workload}/backups":                   model.PermManage,
	"POST /api/v1/devices/{id}/workloads/{workload}/backups":                  model.PermServices,
	"POST /api/v1/devices/{id}/workloads/{workload}/backups/{backup}/test":    model.PermServices,
	"POST /api/v1/devices/{id}/workloads/{workload}/backups/{backup}/restore": model.PermManage,
	"DELETE /api/v1/devices/{id}/workloads/{workload}/backups/{backup}":       model.PermManage,
	"POST /api/v1/devices/{id}/workloads/{workload}/backups/{backup}/copy":    model.PermManage,

	"PUT /api/v1/devices/{id}/workloads/{workload}/reach":    model.PermManage,
	"GET /api/v1/devices/{id}/workloads/{workload}/update":   model.PermManage,
	"POST /api/v1/devices/{id}/workloads/{workload}/update":  model.PermManage,
	"GET /api/v1/devices/{id}/workload-registries":           model.PermManage,
	"POST /api/v1/devices/{id}/workload-registries":          model.PermManage,
	"DELETE /api/v1/devices/{id}/workload-registries/{host}": model.PermManage,
	"POST /api/v1/devices/{id}/kept-workloads/{workload}":    model.PermManage,
	"DELETE /api/v1/devices/{id}/kept-workloads/{workload}":  model.PermManage,
}

// actionPermission is what a device action needs beyond its role.
func actionPermission(id string) string {
	def, ok := actions.Lookup(id)
	switch {
	case !ok || id == "ping_agent" || id == "refresh_metrics":
		return ""
	case def.ServiceAction:
		return model.PermServices
	case id == "update_agent":
		return model.PermManage
	case id == "unlock_screen": // opens the desktop, like viewing the screen
		return model.PermRemoteDesktop
	}
	return model.PermPower
}

func stepPermission(st model.WorkflowStep) string {
	switch st.Type {
	case "wake_device", "sleep_when_idle":
		return model.PermPower
	case "device_action", "service_action":
		return actionPermission(st.ActionType)
	}
	return ""
}

// permitted reports whether no rule takes the permission from the user. When
// the rules cannot be read the answer is no.
func (s *Server) permitted(ctx context.Context, u model.User, deviceID, permission string) bool {
	if permission == "" {
		return true
	}
	rules, err := s.store.AccessRules(ctx)
	if err != nil {
		return false
	}
	if len(rules) == 0 {
		return true
	}
	// An API token may carry a lower role than its owner. Rules for either count.
	owner := u
	if full, err := s.store.GetUser(ctx, u.ID); err == nil {
		owner = full
	}
	return !slices.ContainsFunc(rules, func(rule model.AccessRule) bool {
		return rule.Denies(u, deviceID, permission) || rule.Denies(owner, deviceID, permission)
	})
}

// allowed is permitted with an answer and an audit entry for the caller.
func (s *Server) allowed(w http.ResponseWriter, r *http.Request, u model.User, deviceID, permission string) bool {
	if s.permitted(r.Context(), u, deviceID, permission) {
		return true
	}
	entry := audit.Entry{
		ActorUserID: &u.ID, ActorEmail: u.Email, ActorType: actorTypeFromCtx(r), Action: "access.denied",
		ResourceType: "endpoint", ResourceID: r.Method + " " + r.URL.Path, Outcome: "denied",
		IPAddress: audit.ClientIP(r), UserAgent: r.UserAgent(), Details: map[string]any{"permission": permission},
	}
	if _, err := s.store.GetDevice(r.Context(), deviceID); err == nil {
		entry.DeviceID = &deviceID
	}
	s.audit.Record(r.Context(), entry)
	writeError(w, http.StatusForbidden, "access_rule", "An access rule in Orbit does not let you do this here")
	return false
}

// allowedSteps checks a workflow against the rules of the person who saves or starts it.
func (s *Server) allowedSteps(w http.ResponseWriter, r *http.Request, steps []model.WorkflowStep) bool {
	for _, st := range steps {
		if !s.allowed(w, r, userFromCtx(r), st.DeviceID, stepPermission(st)) {
			return false
		}
	}
	return true
}

// stepAllowed is asked again before each step. A scheduled run counts as one of
// the person who made the workflow.
func (s *Server) stepAllowed(ctx context.Context, jobID string, st model.WorkflowStep, userID *string) error {
	if userID == nil {
		job, err := s.store.GetJob(ctx, jobID)
		if err != nil || job.WorkflowID == nil {
			return err
		}
		wf, err := s.store.GetWorkflow(ctx, *job.WorkflowID)
		if err != nil {
			return err
		}
		if userID = wf.CreatedByUserID; userID == nil {
			return nil
		}
	}
	u, err := s.store.GetUser(ctx, *userID)
	if err != nil {
		return err
	}
	if _, role := workflows.AssessRisk([]model.WorkflowStep{st}); u.Disabled || !u.Role.Allows(role) {
		return errors.New(u.Email + " may no longer do this")
	}
	if !s.permitted(ctx, u, st.DeviceID, stepPermission(st)) {
		return errors.New("an access rule does not let " + u.Email + " do this on the device")
	}
	return nil
}

// ---------- open connections ----------

// liveUse is a connection that ends when its permission does.
type liveUse struct {
	userID, deviceID, permission string
	session                      string // hash of the browser session, empty without one
	role                         model.Role
	cancel                       context.CancelFunc
}

// track ties a connection to the user's rights and browser session. Call the
// returned function when it is over.
func (s *Server) track(r *http.Request, u model.User, deviceID, permission string, role model.Role) (context.Context, func()) {
	ctx, cancel := context.WithCancel(r.Context())
	use := &liveUse{userID: u.ID, deviceID: deviceID, permission: permission, role: role, cancel: cancel}
	if _, ok := s.currentUser(r); ok {
		c, _ := r.Cookie(auth.SessionCookieName)
		use.session = auth.HashToken(c.Value)
	}
	s.liveMu.Lock()
	s.live[use] = true
	s.liveMu.Unlock()
	return ctx, func() {
		cancel()
		s.liveMu.Lock()
		delete(s.live, use)
		s.liveMu.Unlock()
	}
}

func (s *Server) liveUses() []*liveUse {
	s.liveMu.Lock()
	defer s.liveMu.Unlock()
	return slices.Collect(maps.Keys(s.live))
}

// CutEndedSessions ends the connections of browsers that are signed out, whose
// session ran out or whose password was changed.
func (s *Server) CutEndedSessions(ctx context.Context) {
	for _, use := range s.liveUses() {
		if use.session == "" {
			continue
		}
		if _, err := s.store.GetSessionUser(ctx, use.session); errors.Is(err, store.ErrNotFound) {
			use.cancel()
		}
	}
}

// cutWithdrawn ends connections, tunnels and tickets of people who lost the right to them.
func (s *Server) cutWithdrawn(ctx context.Context) {
	users, err := s.store.ListUsers(ctx)
	if err != nil {
		return
	}
	byID, byEmail := map[string]model.User{}, map[string]model.User{}
	for _, u := range users {
		if !u.Disabled {
			byID[u.ID], byEmail[u.Email] = u, u
		}
	}
	lost := func(u model.User, known bool, role model.Role, deviceID, permission string) bool {
		return !known || !u.Role.Allows(role) || !s.permitted(ctx, u, deviceID, permission)
	}
	s.CutEndedSessions(ctx)
	for _, use := range s.liveUses() {
		if u, ok := byID[use.userID]; lost(u, ok, use.role, use.deviceID, use.permission) {
			use.cancel()
		}
	}
	for _, t := range s.tunnels.List() {
		if u, ok := byEmail[t.CreatedBy]; lost(u, ok, model.RoleAdmin, t.DeviceID, model.PermPorts) {
			s.tunnels.Close(t.ID)
		}
	}
	// Tickets live for a minute; asking for a new one is easier than checking them.
	s.ticketMu.Lock()
	clear(s.sshTickets)
	clear(s.remoteTickets)
	s.ticketMu.Unlock()
}

// closeTunnelsOf ends what a person left open, after a new password.
func (s *Server) closeTunnelsOf(email string) {
	for _, t := range s.tunnels.List() {
		if t.CreatedBy == email {
			s.tunnels.Close(t.ID)
		}
	}
}

// ---------- rules ----------

func (s *Server) registerAccessRoutes() {
	handle := func(pattern string, role model.Role, fn http.HandlerFunc) {
		s.mux.Handle(pattern, s.requireSession(role, fn))
	}
	handle("GET /api/v1/security/permissions", model.RoleViewer, s.handleMyPermissions)
	handle("GET /api/v1/security/access", model.RoleAdmin, s.handleListRules)
	handle("POST /api/v1/security/access", model.RoleAdmin, s.handleCreateRule)
	handle("DELETE /api/v1/security/access/{id}", model.RoleAdmin, s.handleDeleteRule)
	handle("POST /api/v1/users", model.RoleAdmin, s.handleCreateUser)
	handle("PATCH /api/v1/users/{id}", model.RoleAdmin, s.handleUpdateUser)
	handle("DELETE /api/v1/users/{id}", model.RoleAdmin, s.handleDeleteUser)
	handle("POST /api/v1/auth/password", model.RoleViewer, s.handleChangePassword)
}

// handleMyPermissions lets the dashboard hide what a rule would refuse anyway.
func (s *Server) handleMyPermissions(w http.ResponseWriter, r *http.Request) {
	u := userFromCtx(r)
	rules, err := s.store.AccessRules(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to load the access rules")
		return
	}
	everywhere, devices := []string{}, map[string][]string{}
	for _, rule := range rules {
		for _, p := range model.Permissions {
			target := rule.DeviceID
			if !rule.Denies(u, target, p) {
				continue
			}
			if target == "" {
				if !slices.Contains(everywhere, p) {
					everywhere = append(everywhere, p)
				}
			} else if !slices.Contains(devices[target], p) {
				devices[target] = append(devices[target], p)
			}
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"denied": everywhere, "denied_on": devices})
}

func (s *Server) handleListRules(w http.ResponseWriter, r *http.Request) {
	rules, err := s.store.AccessRules(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to load the access rules")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"rules": rules, "permissions": model.Permissions})
}

func (s *Server) handleCreateRule(w http.ResponseWriter, r *http.Request) {
	var req struct {
		DeviceID string     `json:"device_id"`
		UserID   string     `json:"user_id"`
		Role     model.Role `json:"role"`
		Denied   []string   `json:"denied"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_body", "Invalid JSON payload")
		return
	}
	if (req.UserID == "") == (req.Role == "") {
		writeError(w, http.StatusBadRequest, "invalid_rule", "A rule is for one user or for one role")
		return
	}
	if req.Role != "" && req.Role.Level() == 0 {
		writeError(w, http.StatusBadRequest, "invalid_rule", "Unknown role")
		return
	}
	denied := []string{}
	for _, p := range req.Denied {
		if !slices.Contains(model.Permissions, p) {
			writeError(w, http.StatusBadRequest, "invalid_rule", "Unknown permission: "+p)
			return
		}
		if !slices.Contains(denied, p) {
			denied = append(denied, p)
		}
	}
	if len(denied) == 0 {
		writeError(w, http.StatusBadRequest, "invalid_rule", "Choose at least one permission to take away")
		return
	}
	if req.UserID != "" {
		if _, err := s.store.GetUser(r.Context(), req.UserID); err != nil {
			writeError(w, http.StatusNotFound, "not_found", "User not found")
			return
		}
	}
	if req.DeviceID != "" {
		if _, err := s.store.GetDevice(r.Context(), req.DeviceID); err != nil {
			writeError(w, http.StatusNotFound, "not_found", "Device not found")
			return
		}
	}
	rule := model.AccessRule{ID: auth.GenerateID("acl"), DeviceID: req.DeviceID, UserID: req.UserID, Role: req.Role, Denied: denied,
		CreatedBy: userFromCtx(r).Email, CreatedAt: time.Now().UTC()}
	if err := s.store.CreateAccessRule(r.Context(), rule); err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to save the rule")
		return
	}
	s.cutWithdrawn(r.Context())
	s.auditSecurity(r, rule.DeviceID, "access.rule_created", "access_rule", rule.ID, map[string]any{"user_id": rule.UserID, "role": string(rule.Role), "denied": denied})
	s.hub.Broadcast("security.updated", map[string]string{"part": "access"})
	writeJSON(w, http.StatusCreated, map[string]any{"rule": rule})
}

func (s *Server) handleDeleteRule(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if err := s.store.DeleteAccessRule(r.Context(), id); err != nil {
		writeError(w, http.StatusNotFound, "not_found", "Rule not found")
		return
	}
	s.auditSecurity(r, "", "access.rule_deleted", "access_rule", id, nil)
	s.hub.Broadcast("security.updated", map[string]string{"part": "access"})
	w.WriteHeader(http.StatusNoContent)
}

// auditSecurity records something a signed-in person did.
// serviceAccount is given when a person did something to one.
func (s *Server) auditSecurity(r *http.Request, deviceID, action, kind, id string, details map[string]any, serviceAccount ...string) {
	u := userFromCtx(r)
	entry := audit.Entry{
		ActorUserID: &u.ID, ActorEmail: u.Email, ActorType: "user", Action: action, ResourceType: kind, ResourceID: id,
		Outcome: "success", IPAddress: audit.ClientIP(r), UserAgent: r.UserAgent(), Details: details,
	}
	if len(serviceAccount) > 0 {
		entry.ServiceAccountID = serviceAccount[0]
	}
	serviceFrom(r).sign(&entry)
	if deviceID != "" {
		entry.DeviceID = &deviceID
	}
	s.audit.Record(context.WithoutCancel(r.Context()), entry)
}

// ---------- users ----------

// confirmPassword asks the signed-in person for their password again.
func (s *Server) confirmPassword(w http.ResponseWriter, r *http.Request, password string) bool {
	u := userFromCtx(r)
	_, hash, err := s.store.GetUserByEmail(r.Context(), u.Email)
	if err == nil && s.passwordAttempt(u.ID, func() bool { return auth.VerifyPassword(password, hash) }) {
		return true
	}
	s.audit.Record(r.Context(), audit.Entry{
		ActorUserID: &u.ID, ActorEmail: u.Email, ActorType: "user", Action: "auth.password_check_failed", ResourceType: "endpoint",
		ResourceID: r.Method + " " + r.URL.Path, Outcome: "denied", IPAddress: audit.ClientIP(r), UserAgent: r.UserAgent(),
	})
	writeError(w, http.StatusForbidden, "password_required", "Wrong password, or too many attempts. Wait a few minutes.")
	return false
}

func (s *Server) handleCreateUser(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Email           string     `json:"email"`
		Name            string     `json:"name"`
		Role            model.Role `json:"role"`
		Password        string     `json:"password"`
		CurrentPassword string     `json:"current_password"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_body", "Invalid JSON payload")
		return
	}
	email, name := strings.ToLower(strings.TrimSpace(req.Email)), strings.TrimSpace(req.Name)
	if !strings.Contains(email, "@") || len(email) > 200 || len(name) > 100 {
		writeError(w, http.StatusBadRequest, "invalid_email", "A valid email address is required")
		return
	}
	if name == "" {
		name, _, _ = strings.Cut(email, "@")
	}
	if req.Role.Level() == 0 {
		writeError(w, http.StatusBadRequest, "invalid_role", "Unknown role")
		return
	}
	hash, err := auth.HashPassword(req.Password)
	if err != nil {
		writeError(w, http.StatusBadRequest, "weak_password", err.Error())
		return
	}
	if !s.confirmPassword(w, r, req.CurrentPassword) {
		return
	}
	u, err := s.store.CreateUser(r.Context(), email, name, hash, req.Role)
	if err != nil {
		writeError(w, http.StatusConflict, "user_exists", "There is already a user with this email address")
		return
	}
	s.auditSecurity(r, "", "user.created", "user", u.ID, map[string]any{"email": u.Email, "role": string(u.Role)})
	writeJSON(w, http.StatusCreated, map[string]any{"user": u})
}

func (s *Server) handleUpdateUser(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var req struct {
		Role            *model.Role `json:"role"`
		Disabled        *bool       `json:"disabled"`
		Password        *string     `json:"password"`
		CurrentPassword string      `json:"current_password"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_body", "Invalid JSON payload")
		return
	}
	if id == userFromCtx(r).ID {
		writeError(w, http.StatusConflict, "own_account", "Another administrator must change your account")
		return
	}
	if req.Role != nil && req.Role.Level() == 0 {
		writeError(w, http.StatusBadRequest, "invalid_role", "Unknown role")
		return
	}
	hash := ""
	if req.Password != nil {
		var err error
		if hash, err = auth.HashPassword(*req.Password); err != nil {
			writeError(w, http.StatusBadRequest, "weak_password", err.Error())
			return
		}
	}
	// Taking rights away must be quick; giving them needs the password.
	gives := req.Password != nil || req.Role != nil || req.Disabled != nil && !*req.Disabled
	if gives && !s.confirmPassword(w, r, req.CurrentPassword) {
		return
	}
	details := map[string]any{}
	var err error
	if req.Role != nil {
		details["role"] = string(*req.Role)
		err = s.store.SetUserRole(r.Context(), id, *req.Role)
	}
	if err == nil && req.Disabled != nil {
		details["disabled"] = *req.Disabled
		err = s.store.SetUserDisabled(r.Context(), id, *req.Disabled)
	}
	if err == nil && hash != "" {
		details["password"] = "changed"
		err = s.store.SetUserPassword(r.Context(), id, hash)
	}
	if !userChanged(w, err) {
		return
	}
	s.cutWithdrawn(r.Context())
	s.auditSecurity(r, "", "user.updated", "user", id, details)
	u, err := s.store.GetUser(r.Context(), id)
	if err == nil && hash != "" {
		s.closeTunnelsOf(u.Email)
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to load the user")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"user": u})
}

func userChanged(w http.ResponseWriter, err error) bool {
	switch {
	case err == nil:
		return true
	case errors.Is(err, store.ErrNotFound):
		writeError(w, http.StatusNotFound, "not_found", "User not found")
	case errors.Is(err, store.ErrLastAdmin):
		writeError(w, http.StatusConflict, "last_admin", err.Error())
	default:
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to change the user")
	}
	return false
}

func (s *Server) handleDeleteUser(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if id == userFromCtx(r).ID {
		writeError(w, http.StatusConflict, "own_account", "Another administrator must change your account")
		return
	}
	if r.URL.Query().Get("confirm") != "true" {
		writeError(w, http.StatusBadRequest, "confirmation_required", "Deleting a user requires confirm=true")
		return
	}
	u, err := s.store.GetUser(r.Context(), id)
	if err == nil {
		err = s.store.DeleteUser(r.Context(), id)
	}
	if !userChanged(w, err) {
		return
	}
	s.cutWithdrawn(r.Context())
	s.auditSecurity(r, "", "user.deleted", "user", id, map[string]any{"email": u.Email})
	w.WriteHeader(http.StatusNoContent)
}

// handleChangePassword changes the own password and signs out everywhere else.
func (s *Server) handleChangePassword(w http.ResponseWriter, r *http.Request) {
	u := userFromCtx(r)
	var req struct {
		CurrentPassword string `json:"current_password"`
		Password        string `json:"password"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_body", "Invalid JSON payload")
		return
	}
	hash, err := auth.HashPassword(req.Password)
	if err != nil {
		writeError(w, http.StatusBadRequest, "weak_password", err.Error())
		return
	}
	if !s.confirmPassword(w, r, req.CurrentPassword) {
		return
	}
	raw, sessHash, _, err := auth.GenerateToken("chs_", 32)
	if err == nil {
		err = s.store.SetUserPassword(r.Context(), u.ID, hash)
	}
	if err == nil {
		err = s.store.CreateSession(r.Context(), u.ID, sessHash, audit.ClientIP(r), r.UserAgent(), s.cfg.SessionTTL)
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to change the password")
		return
	}
	s.setSessionCookie(w, raw)
	s.closeTunnelsOf(u.Email)
	s.CutEndedSessions(r.Context())
	s.auditSecurity(r, "", "auth.password_changed", "user", u.ID, nil)
	w.WriteHeader(http.StatusNoContent)
}

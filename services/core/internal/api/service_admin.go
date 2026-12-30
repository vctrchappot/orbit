package api

// What administrators decide about the Service API, in the dashboard only: every
// route here needs a browser session, and whatever gives rights the password.

import (
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/vctr/compute-hub/services/core/internal/auth"
	"github.com/vctr/compute-hub/services/core/internal/model"
	"github.com/vctr/compute-hub/services/core/internal/store"
)

const (
	maxServiceAccounts    = 50
	maxServiceCredentials = 10 // that work at the same time, for each account
)

func (s *Server) registerServiceAdminRoutes() {
	handle := func(pattern string, fn http.HandlerFunc) {
		s.mux.Handle(pattern, s.requireSession(model.RoleAdmin, fn))
	}
	handle("GET /api/v1/service-accounts", s.handleListServiceAccounts)
	handle("PUT /api/v1/service-accounts/enabled", s.handleEnableServiceAPI)
	handle("POST /api/v1/service-accounts", s.handleSaveServiceAccount)
	handle("PUT /api/v1/service-accounts/{account}", s.handleSaveServiceAccount)
	handle("POST /api/v1/service-accounts/{account}/disable", s.handleDisableServiceAccount)
	handle("DELETE /api/v1/service-accounts/{account}", s.handleDeleteServiceAccount)
	handle("POST /api/v1/service-accounts/{account}/credentials", s.handleCreateServiceCredential)
	handle("DELETE /api/v1/service-accounts/{account}/credentials/{credential}", s.handleRevokeServiceCredential)
	handle("POST /api/v1/service-blueprints/{blueprint}/decision", s.handleDecideBlueprint)
}

func (s *Server) servicesChanged() { s.hub.Broadcast("services.updated", map[string]string{}) }

func (s *Server) serviceAccount(w http.ResponseWriter, r *http.Request) (model.ServiceAccount, bool) {
	a, err := s.store.GetServiceAccount(r.Context(), r.PathValue("account"))
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "not_found", "Service account not found")
	} else if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to load the service account")
	}
	return a, err == nil
}

func (s *Server) handleListServiceAccounts(w http.ResponseWriter, r *http.Request) {
	type accountView struct {
		model.ServiceAccount
		// Sponsor is the address of the administrator who vouches for it; empty when
		// nobody does any more, so that the account can do nothing.
		Sponsor     string                    `json:"sponsor"`
		Usage       quotaUse                  `json:"usage"`
		Credentials []model.ServiceCredential `json:"credentials"`
	}
	type adminBlueprint struct {
		blueprintView
		AccountID string   `json:"service_account_id"`
		DecidedBy string   `json:"decided_by,omitempty"`
		Root      []string `json:"root_containers"`
	}
	ctx := r.Context()
	enabled, err := s.store.ServiceAPIEnabled(ctx)
	accounts, err2 := s.store.ListServiceAccounts(ctx)
	credentials, err3 := s.store.ListServiceCredentials(ctx)
	blueprints, err4 := s.store.ListServiceBlueprints(ctx, "")
	users, err5 := s.store.ListUsers(ctx)
	if errors.Join(err, err2, err3, err4, err5) != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to load the service accounts")
		return
	}
	out, plans := []accountView{}, []adminBlueprint{}
	for _, a := range accounts {
		rows, err := s.store.ListServiceWorkloads(ctx, a.ID)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal_error", "Failed to load the workloads")
			return
		}
		v := accountView{ServiceAccount: a, Usage: s.quotaUsed(rows), Credentials: []model.ServiceCredential{}}
		for _, c := range credentials {
			if c.AccountID == a.ID {
				v.Credentials = append(v.Credentials, c)
			}
		}
		if i := slices.IndexFunc(users, func(u model.User) bool { return u.ID == a.SponsorID }); i >= 0 && !users[i].Disabled && users[i].Role.Allows(model.RoleAdmin) {
			v.Sponsor = users[i].Email
		}
		out = append(out, v)
	}
	for _, b := range blueprints {
		var spec blueprintSpec
		_ = json.Unmarshal(b.Spec, &spec)
		plans = append(plans, adminBlueprint{viewBlueprint(b), b.AccountID, b.DecidedBy, append([]string{}, spec.root()...)})
	}
	writeJSON(w, http.StatusOK, map[string]any{"enabled": enabled, "base_path": serviceBase, "api_version": ServiceAPIVersion, "available_scopes": model.ServiceScopes, "accounts": out, "blueprints": plans})
}

func (s *Server) handleEnableServiceAPI(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Enabled  bool   `json:"enabled"`
		Password string `json:"password"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_body", "Invalid JSON payload")
		return
	}
	if req.Enabled && !s.confirmPassword(w, r, req.Password) {
		return
	}
	if err := s.store.SetServiceAPIEnabled(r.Context(), req.Enabled); err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to save the change")
		return
	}
	action := "service_api.disabled"
	if req.Enabled {
		action = "service_api.enabled"
	}
	s.auditSecurity(r, "", action, "service_api", "", nil)
	s.servicesChanged()
	w.WriteHeader(http.StatusNoContent)
}

// handleSaveServiceAccount creates an account or replaces its settings. Whoever
// saves it vouches for it from then on.
func (s *Server) handleSaveServiceAccount(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name     string             `json:"name"`
		Scopes   []string           `json:"scopes"`
		Networks []string           `json:"networks"`
		Devices  []string           `json:"devices"`
		Quota    model.ServiceQuota `json:"quota"`
		Password string             `json:"password"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_body", "Invalid JSON payload")
		return
	}
	now, u := time.Now().UTC(), userFromCtx(r)
	a, exists := model.ServiceAccount{ID: auth.GenerateID("sa"), CreatedAt: now}, r.PathValue("account") != ""
	if exists {
		var ok bool
		if a, ok = s.serviceAccount(w, r); !ok {
			return
		}
	}
	list, err := s.store.ListServiceAccounts(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to load the service accounts")
		return
	}
	a.Name, a.SponsorID, a.Disabled, a.Quota, a.UpdatedAt = strings.TrimSpace(req.Name), u.ID, false, req.Quota, now
	a.Scopes, a.Networks, a.Devices = []string{}, []string{}, []string{}
	bad := func(message string) { writeError(w, http.StatusBadRequest, "invalid_account", message) }
	if a.Name == "" || len(a.Name) > 60 {
		bad("The name must have 1 to 60 characters")
		return
	}
	if slices.ContainsFunc(list, func(o model.ServiceAccount) bool { return o.ID != a.ID && strings.EqualFold(o.Name, a.Name) }) {
		writeError(w, http.StatusConflict, "name_taken", "Another service account has this name")
		return
	}
	if !exists && len(list) >= maxServiceAccounts {
		writeError(w, http.StatusConflict, "too_many", "There are too many service accounts. Delete some first.")
		return
	}
	for _, scope := range model.ServiceScopes { // in this order, each once
		if slices.Contains(req.Scopes, scope) {
			a.Scopes = append(a.Scopes, scope)
		}
	}
	for _, scope := range req.Scopes {
		if !slices.Contains(model.ServiceScopes, scope) {
			bad("Unknown scope: " + scope)
			return
		}
	}
	if len(a.Scopes) == 0 {
		bad("Choose at least one scope")
		return
	}
	for _, raw := range req.Networks {
		n, ok := serviceNetwork(raw)
		if !ok {
			bad("Not an address or network of the tailnet or of this server: " + raw)
			return
		}
		if !slices.Contains(a.Networks, n.String()) {
			a.Networks = append(a.Networks, n.String())
		}
	}
	if len(a.Networks) == 0 || len(a.Networks) > 50 {
		bad("Say from which 1 to 50 addresses the service calls")
		return
	}
	for _, id := range req.Devices {
		if slices.Contains(a.Devices, id) {
			continue
		}
		if _, err := s.store.GetDevice(r.Context(), id); err != nil {
			bad("A chosen device does not exist")
			return
		}
		// Nobody can hand out what a rule keeps from them.
		if !s.allowed(w, r, u, id, model.PermManage) || !s.allowed(w, r, u, id, model.PermServices) {
			return
		}
		a.Devices = append(a.Devices, id)
	}
	if q := a.Quota; min(q.Workloads, q.MemoryMB, q.PIDs, q.Ports, q.DataMB, q.Backups) < 0 || !(q.CPUs >= 0) {
		bad("A quota cannot be negative")
		return
	}
	if !s.confirmPassword(w, r, req.Password) {
		return
	}
	if err := s.store.SaveServiceAccount(r.Context(), a, exists); err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to save the service account")
		return
	}
	action, status := "service_account.created", http.StatusCreated
	if exists {
		action, status = "service_account.changed", http.StatusOK
	}
	s.auditSecurity(r, "", action, "service_account", a.ID, map[string]any{"name": a.Name, "scopes": a.Scopes, "networks": a.Networks, "devices": a.Devices, "quota": a.Quota}, a.ID)
	s.servicesChanged()
	writeJSON(w, status, map[string]any{"account": a})
}

// handleDisableServiceAccount works at once and without the password. Its
// workloads go on. Saving the account enables it again.
func (s *Server) handleDisableServiceAccount(w http.ResponseWriter, r *http.Request) {
	a, ok := s.serviceAccount(w, r)
	if !ok {
		return
	}
	if err := s.store.DisableServiceAccount(r.Context(), a.ID); err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to disable the service account")
		return
	}
	s.auditSecurity(r, "", "service_account.changed", "service_account", a.ID, map[string]any{"name": a.Name, "disabled": true}, a.ID)
	s.servicesChanged()
	w.WriteHeader(http.StatusNoContent)
}

// handleDeleteServiceAccount deletes no workloads: they belong to the people who
// use Orbit afterwards.
func (s *Server) handleDeleteServiceAccount(w http.ResponseWriter, r *http.Request) {
	if !confirmed(w, r, "Deleting a service account") {
		return
	}
	a, ok := s.serviceAccount(w, r)
	if !ok {
		return
	}
	s.workloads.change.Lock()
	defer s.workloads.change.Unlock()
	rows, err := s.store.ListServiceWorkloads(r.Context(), a.ID)
	if err == nil {
		err = s.store.DeleteServiceAccount(r.Context(), a.ID)
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to delete the service account")
		return
	}
	s.auditSecurity(r, "", "service_account.deleted", "service_account", a.ID, map[string]any{"name": a.Name, "workloads_handed_over": len(rows)}, a.ID)
	for _, id := range a.Devices {
		s.workloadsChanged(id)
	}
	s.servicesChanged()
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleCreateServiceCredential(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Label         string `json:"label"`
		ExpiresInDays int    `json:"expires_in_days"`
		Password      string `json:"password"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_body", "Invalid JSON payload")
		return
	}
	a, ok := s.serviceAccount(w, r)
	if !ok {
		return
	}
	label := strings.TrimSpace(req.Label)
	if len(label) > 60 || req.ExpiresInDays < 1 || req.ExpiresInDays > 365 {
		writeError(w, http.StatusBadRequest, "invalid_credential", "A credential works for 1 to 365 days; its name has up to 60 characters")
		return
	}
	list, err := s.store.ListServiceCredentials(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to load the credentials")
		return
	}
	valid := 0
	for _, c := range list {
		if c.AccountID == a.ID && c.RevokedAt == nil && time.Now().Before(c.ExpiresAt) {
			valid++
		}
	}
	if valid >= maxServiceCredentials {
		writeError(w, http.StatusConflict, "too_many", "This account has too many credentials. Revoke one first.")
		return
	}
	if !s.confirmPassword(w, r, req.Password) {
		return
	}
	c, raw, err := s.store.CreateServiceCredential(r.Context(), a.ID, label, userFromCtx(r).Email, time.Now().Add(time.Duration(req.ExpiresInDays)*24*time.Hour))
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to create the credential")
		return
	}
	s.auditSecurity(r, "", "service_credential.created", "service_credential", c.ID, map[string]any{"account": a.Name, "label": label, "prefix": c.Prefix, "expires_at": c.ExpiresAt}, a.ID)
	s.servicesChanged()
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusCreated, map[string]any{"credential": c, "token": raw})
}

func (s *Server) handleRevokeServiceCredential(w http.ResponseWriter, r *http.Request) {
	a, ok := s.serviceAccount(w, r)
	if !ok {
		return
	}
	id := r.PathValue("credential")
	if err := s.store.RevokeServiceCredential(r.Context(), a.ID, id); errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "not_found", "Working credential not found")
		return
	} else if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to revoke the credential")
		return
	}
	s.auditSecurity(r, "", "service_credential.revoked", "service_credential", id, map[string]any{"account": a.Name}, a.ID)
	s.servicesChanged()
	w.WriteHeader(http.StatusNoContent)
}

// handleDecideBlueprint is where an administrator takes over what a service wants
// to run. Root in a container has to be allowed on top.
func (s *Server) handleDecideBlueprint(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Decision  string `json:"decision"`
		Note      string `json:"note"`
		AllowRoot bool   `json:"allow_root"`
		Password  string `json:"password"`
	}
	if err := decodeJSON(r, &req); err != nil || len(req.Note) > 500 {
		writeError(w, http.StatusBadRequest, "invalid_body", "Invalid JSON payload")
		return
	}
	list, err := s.store.ListServiceBlueprints(r.Context(), "")
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to load the blueprints")
		return
	}
	i := slices.IndexFunc(list, func(b store.ServiceBlueprint) bool { return b.ID == r.PathValue("blueprint") })
	if i < 0 {
		writeError(w, http.StatusNotFound, "not_found", "Blueprint not found")
		return
	}
	b := list[i]
	var spec blueprintSpec
	if json.Unmarshal(b.Spec, &spec) != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to read the blueprint")
		return
	}
	from := map[string][]string{
		model.BlueprintApproved: {model.BlueprintPending, model.BlueprintRevoked, model.BlueprintRejected},
		model.BlueprintRejected: {model.BlueprintPending},
		model.BlueprintRevoked:  {model.BlueprintApproved},
	}[req.Decision]
	if from == nil {
		writeError(w, http.StatusBadRequest, "invalid_decision", "Choose approved, rejected or revoked")
		return
	}
	if !slices.Contains(from, b.Status) {
		writeError(w, http.StatusConflict, "changed_meanwhile", "This blueprint is "+b.Status+" already")
		return
	}
	root := spec.root()
	if req.Decision == model.BlueprintApproved {
		if len(root) > 0 && !req.AllowRoot {
			writeError(w, http.StatusBadRequest, "root_not_allowed", "Root inside the container has to be allowed separately for: "+strings.Join(root, ", "))
			return
		}
		if err := spec.check(); err != nil { // the rules may be stricter by now
			writeError(w, http.StatusConflict, "invalid_workload", err.Error())
			return
		}
		if !s.confirmPassword(w, r, req.Password) {
			return
		}
	}
	// A deployment that is on its way decides before or after this, not in between.
	s.workloads.change.Lock()
	err = s.store.DecideServiceBlueprint(r.Context(), b.ID, b.Status, req.Decision, strings.TrimSpace(req.Note), userFromCtx(r).Email)
	s.workloads.change.Unlock()
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusConflict, "changed_meanwhile", "Somebody else already decided. Reload the page.")
		return
	} else if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to save the decision")
		return
	}
	s.auditSecurity(r, "", "service_blueprint."+req.Decision, "service_blueprint", b.ID,
		map[string]any{"name": b.Name, "version": b.Version, "images": spec.images(), "root_in_container": root, "reason": strings.TrimSpace(req.Note)}, b.AccountID)
	s.servicesChanged()
	w.WriteHeader(http.StatusNoContent)
}

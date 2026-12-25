package api

// Security reports: devices describe their own state, Orbit rates it, compares
// it with the device's profile and says when something new appears.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/vctr/compute-hub/services/core/internal/audit"
	"github.com/vctr/compute-hub/services/core/internal/auth"
	"github.com/vctr/compute-hub/services/core/internal/config"
	"github.com/vctr/compute-hub/services/core/internal/model"
	"github.com/vctr/compute-hub/services/core/internal/notify"
	"github.com/vctr/compute-hub/services/core/internal/releases"
	"github.com/vctr/compute-hub/services/core/internal/security"
	"github.com/vctr/compute-hub/services/core/internal/store"
)

const (
	securityTick  = 20 * time.Second
	scanEvery     = 15 * time.Minute
	scanTimeout   = 90 * time.Second
	scansAtOnce   = 3
	loginLimit    = 10 // failed sign-ins to Orbit per address
	loginWindow   = 5 * time.Minute
	loginSurge    = 50 // failed logins a device reports for one day
	ephemeralPort = 32768
)

// securityState is what the server remembers between requests.
type securityState struct {
	signer *security.Signer // nil when the key could not be prepared

	mu       sync.Mutex
	scanned  map[string]time.Time // last attempt per device
	scanning map[string]bool
	probes   map[string]keyGrant  // key that tests signing in, per device
	synced   map[string]string    // key list a device last confirmed
	retryAt  map[string]time.Time // when to try the keys again after an error
	locks    map[string]*sync.Mutex
	logins   map[string][]time.Time // failed sign-ins per address
	ways     map[string]access      // what was tested before a change made by hand
	deciding sync.Mutex             // one keep or undo at a time

	// Shortened and replaced by tests.
	pause time.Duration
	dial  func(ctx context.Context, host string, port int, user string, signer sshSigner) error
}

func newSecurityState(cfg config.Config, logger *slog.Logger) *securityState {
	st := &securityState{
		scanned: map[string]time.Time{}, scanning: map[string]bool{}, probes: map[string]keyGrant{}, synced: map[string]string{},
		retryAt: map[string]time.Time{}, locks: map[string]*sync.Mutex{}, logins: map[string][]time.Time{}, ways: map[string]access{},
		pause: 3 * time.Second, dial: trySSH,
	}
	path := cfg.HelperKeyPath
	if path == "" {
		path = filepath.Join(filepath.Dir(cfg.DBPath), "helper.key")
	}
	signer, err := security.LoadSigner(path)
	if err != nil {
		logger.Error("changes to SSH and firewalls are off: the key could not be prepared", "error", err)
		return st
	}
	st.signer = &signer
	return st
}

// wake makes the next tick look at a device that just connected.
func (st *securityState) wake(deviceID string) {
	st.mu.Lock()
	defer st.mu.Unlock()
	delete(st.scanned, deviceID)
	delete(st.synced, deviceID)
	delete(st.retryAt, deviceID)
}

func (st *securityState) lock(deviceID string) *sync.Mutex {
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.locks[deviceID] == nil {
		st.locks[deviceID] = &sync.Mutex{}
	}
	return st.locks[deviceID]
}

func (s *Server) registerSecurityRoutes() {
	handle := func(pattern string, role model.Role, fn http.HandlerFunc) {
		s.mux.Handle(pattern, s.requireSession(role, fn))
	}
	handle("GET /api/v1/security", model.RoleViewer, s.handleSecurityOverview)
	handle("GET /api/v1/devices/{id}/security", model.RoleOperator, s.handleDeviceSecurity)
	handle("POST /api/v1/devices/{id}/security/scan", model.RoleOperator, s.handleSecurityScan)
	handle("POST /api/v1/devices/{id}/security/plan", model.RoleAdmin, s.handleSecurityPlan)
	handle("POST /api/v1/devices/{id}/security/changes", model.RoleAdmin, s.handleCreateChange)
	handle("POST /api/v1/devices/{id}/security/helper/off", model.RoleAdmin, s.handleHelperOff)
	handle("GET /api/v1/security/changes", model.RoleOperator, s.handleListChanges)
	handle("POST /api/v1/security/changes/{id}/keep", model.RoleAdmin, s.handleKeepChange)
	handle("POST /api/v1/security/changes/{id}/undo", model.RoleAdmin, s.handleUndoChange)

	handle("GET /api/v1/security/policies", model.RoleViewer, s.handleListPolicies)
	handle("POST /api/v1/security/policies", model.RoleAdmin, s.handleCreatePolicy)
	handle("PUT /api/v1/security/policies/{id}", model.RoleAdmin, s.handleUpdatePolicySettings)
	handle("DELETE /api/v1/security/policies/{id}", model.RoleAdmin, s.handleDeletePolicy)
	handle("PUT /api/v1/security/policies/{id}/devices", model.RoleAdmin, s.handleAssignPolicy)

	handle("GET /api/v1/security/keys", model.RoleOperator, s.handleListKeys)
	handle("POST /api/v1/security/keys", model.RoleAdmin, s.handleCreateKey)
	handle("PATCH /api/v1/security/keys/{id}", model.RoleAdmin, s.handleUpdateKey)
	handle("POST /api/v1/security/keys/{id}/rotate", model.RoleAdmin, s.handleRotateKey)
	handle("POST /api/v1/security/keys/{id}/revoke", model.RoleAdmin, s.handleRevokeKey)
	handle("DELETE /api/v1/security/keys/{id}", model.RoleAdmin, s.handleDeleteKey)

	s.mux.HandleFunc("GET /api/v1/agent/security", s.requireAgent(s.handleAgentServerKey))
	s.mux.HandleFunc("POST /api/v1/agent/security/changes/{id}/claim", s.requireAgent(s.handleAgentClaim))
	s.mux.HandleFunc("POST /api/v1/agent/security/changes/{id}/result", s.requireAgent(s.handleAgentResult))
	s.mux.HandleFunc("GET /api/v1/agent/helper/manifest", s.requireAgent(s.handleHelperManifest))
	s.mux.HandleFunc("GET /api/v1/agent/helper/files/{platform}/{name}", s.requireAgent(s.handleHelperFile))
}

// ---------- background ----------

func (s *Server) runSecurity(ctx context.Context) {
	s.recoverChanges(ctx)
	ticker := time.NewTicker(securityTick)
	defer ticker.Stop()
	slots := make(chan struct{}, scansAtOnce)
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.securityRound(ctx, time.Now(), slots)
		}
	}
}

func (s *Server) securityRound(ctx context.Context, now time.Time, slots chan struct{}) {
	s.settleChanges(ctx, now)
	devices, err := s.store.ListDevices(ctx)
	if err != nil {
		return
	}
	for _, d := range devices {
		if d.IsDemo || !s.hub.IsAgentConnected(d.ID) {
			continue
		}
		s.security.mu.Lock()
		due := d.Capabilities.Security && now.Sub(s.security.scanned[d.ID]) >= scanEvery
		s.security.mu.Unlock()
		go func() {
			slots <- struct{}{}
			defer func() { <-slots }()
			if err := s.syncDeviceKeys(ctx, d, false); err != nil {
				s.logger.Warn("SSH keys could not be updated", "device_id", d.ID, "error", err)
			}
			if due {
				if _, err := s.scan(ctx, d); err != nil {
					s.logger.Warn("security report failed", "device_id", d.ID, "error", err)
				}
			}
		}()
	}
}

var errScanning = errors.New("this device is already being checked")

// scan asks a device for its state and stores it.
func (s *Server) scan(ctx context.Context, dev model.Device) (security.Report, error) {
	st := s.security
	st.mu.Lock()
	if st.scanning[dev.ID] {
		st.mu.Unlock()
		return security.Report{}, errScanning
	}
	st.scanning[dev.ID] = true
	st.scanned[dev.ID] = time.Now()
	st.mu.Unlock()
	defer func() {
		st.mu.Lock()
		delete(st.scanning, dev.ID)
		st.mu.Unlock()
	}()
	var answer struct {
		Report *security.Report `json:"report"`
	}
	if err := s.ask(ctx, dev.ID, "security", nil, scanTimeout, &answer); err != nil {
		return security.Report{}, err
	}
	if answer.Report == nil {
		return security.Report{}, errors.New("the device sent no report")
	}
	r := *answer.Report
	r.CollectedAt = time.Now().UTC() // the clock of the device may be wrong
	if err := s.store.SaveSecurityReport(ctx, dev.ID, r); err != nil {
		return r, err
	}
	s.noteNews(ctx, dev, r)
	s.hub.Broadcast("security.updated", map[string]string{"device_id": dev.ID})
	return r, nil
}

// ask sends a question to an agent and decodes the answer, or its error.
func (s *Server) ask(ctx context.Context, deviceID, kind string, params any, timeout time.Duration, out any) error {
	raw, err := s.hub.Request(ctx, deviceID, auth.GenerateID("sec"), kind, params, timeout)
	if err != nil {
		return err
	}
	var failed struct {
		Error string `json:"error"`
	}
	if err := json.Unmarshal(raw, &failed); err != nil {
		return errors.New("the answer of the device is malformed")
	}
	if failed.Error != "" {
		return agentError(failed.Error)
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(raw, out)
}

// agentError is an answer of the device, unlike a lost connection.
type agentError string

func (e agentError) Error() string { return string(e) }

// noteNews reports keys, administrators and public ports that were not there
// before. What a device already had when Orbit first looked is not news.
func (s *Server) noteNews(ctx context.Context, dev model.Device, r security.Report) {
	tell := func(kind string, values []string, title func(string) string, body, action string) {
		fresh, err := s.store.NoteSeen(ctx, dev.ID, kind, values)
		if err != nil {
			s.logger.Warn("security news could not be stored", "error", err)
			return
		}
		for i, v := range fresh {
			s.audit.Record(ctx, audit.Entry{ActorType: "system", DeviceID: &dev.ID, Action: action, ResourceType: "device", ResourceID: dev.ID, Outcome: "success", Details: map[string]any{"found": v}})
			if i < 3 {
				s.send(ctx, notify.Message{Kind: model.NotifySecurity, Title: title(v), Body: body, URL: "/devices/" + dev.ID + "#security", Topic: kind + ":" + dev.ID + ":" + v})
			}
		}
	}
	if _, unknown := r.Unknown["keys"]; !unknown {
		keys := []string{}
		names := map[string]string{}
		for _, k := range r.Keys {
			if !k.Managed {
				keys = append(keys, k.Fingerprint)
				names[k.Fingerprint] = k.Comment
			}
		}
		tell("key", keys, func(v string) string {
			if names[v] != "" {
				return "New SSH key on " + dev.Name + ": " + names[v]
			}
			return "New SSH key on " + dev.Name
		}, "It was not added with Orbit. If you do not know it, remove it on the device.", "security.new_key")
	}
	if _, unknown := r.Unknown["accounts"]; !unknown {
		admins := []string{}
		for _, a := range r.Accounts {
			if a.Admin {
				admins = append(admins, a.Name)
			}
		}
		tell("admin", admins, func(v string) string { return "New administrator on " + dev.Name + ": " + v },
			"Check on the device whether this account belongs there.", "security.new_admin")
	}
	if _, unknown := r.Unknown["ports"]; !unknown {
		ports := []string{}
		for _, p := range r.Ports {
			public := p.Scope == "public" || p.Scope == "any" && r.PublicIP
			// High ports come and go with ordinary programs.
			if v := fmt.Sprint(p.Port); public && p.Port < ephemeralPort && !slices.Contains(ports, v) {
				ports = append(ports, v)
			}
		}
		tell("port", ports, func(v string) string { return "Port " + v + " of " + dev.Name + " is open to the internet" },
			"The device has a public address and a program now listens there.", "security.new_port")
	}
	if r.Firewall != nil && r.Firewall.Enabled != nil && *r.Firewall.Enabled {
		_, _ = s.store.NoteSeen(ctx, dev.ID, "firewall", []string{"on"})
	}
}

// securityProblems adds lasting problems to those the alerts watch.
func (s *Server) securityProblems(ctx context.Context, out findings, d model.Device) error {
	if !d.Capabilities.Security {
		return nil
	}
	keys := map[string]string{"firewall": "firewall:" + d.ID, "logins": "logins:" + d.ID, "drift": "drift:" + d.ID}
	r, err := s.store.SecurityReport(ctx, d.ID)
	if err != nil {
		for _, k := range keys {
			out.unknown[k] = true
		}
		return nil
	}
	url := "/devices/" + d.ID + "#security"
	add := func(key, title, body string) {
		out.problems[key] = problem{Message: notify.Message{Kind: model.NotifySecurity, Title: title, Body: body, URL: url}}
	}
	if r.Firewall == nil || r.Firewall.Enabled == nil {
		out.unknown[keys["firewall"]] = true
	} else if !*r.Firewall.Enabled {
		wasOn, err := s.store.WasSeen(ctx, d.ID, "firewall", "on")
		if err != nil {
			return err
		}
		if wasOn {
			add(keys["firewall"], "The firewall of "+d.Name+" is off", "It was on before. Turn it on again unless you did this on purpose.")
		}
	}
	if r.Logins != nil && r.Logins.Failed >= loginSurge {
		body := fmt.Sprintf("%d sign-ins failed within a day.", r.Logins.Failed)
		if len(r.Logins.Sources) > 0 {
			body += " Most came from " + r.Logins.Sources[0].Address + "."
		}
		add(keys["logins"], "Many failed sign-ins on "+d.Name, body)
	}
	policy, steps, _, err := s.drift(ctx, d.ID, r)
	if err != nil {
		return err
	}
	if len(steps) > 0 {
		names := []string{}
		for _, st := range steps {
			names = append(names, st.Setting)
		}
		p := problem{hold: time.Hour, Message: notify.Message{Kind: model.NotifySecurity, URL: url,
			Title: d.Name + " no longer matches the profile “" + policy.Name + "”", Body: "Different: " + strings.Join(slices.Compact(names), ", ") + "."}}
		out.problems[keys["drift"]] = p
	}
	return nil
}

// drift compares a report with the profile of the device.
func (s *Server) drift(ctx context.Context, deviceID string, r security.Report) (*security.Policy, []security.Step, security.Change, error) {
	assigned, err := s.store.SecurityAssignments(ctx)
	if err != nil || assigned[deviceID] == "" {
		return nil, nil, security.Change{}, err
	}
	policies, err := s.store.SecurityPolicies(ctx)
	if err != nil {
		return nil, nil, security.Change{}, err
	}
	i := slices.IndexFunc(policies, func(p security.Policy) bool { return p.ID == assigned[deviceID] })
	if i < 0 {
		return nil, nil, security.Change{}, nil
	}
	steps, fix := security.Compare(policies[i].Settings, r)
	return &policies[i], steps, fix, nil
}

// ---------- failed sign-ins to Orbit ----------

func (s *Server) loginBlocked(r *http.Request) bool {
	s.security.mu.Lock()
	defer s.security.mu.Unlock()
	ip, recent := audit.ClientIP(r), []time.Time{}
	for _, t := range s.security.logins[ip] {
		if time.Since(t) < loginWindow {
			recent = append(recent, t)
		}
	}
	if len(recent) == 0 {
		delete(s.security.logins, ip)
		return false
	}
	s.security.logins[ip] = recent
	return len(recent) >= loginLimit
}

func (s *Server) noteFailedLogin(r *http.Request, email string) {
	ip := audit.ClientIP(r)
	s.security.mu.Lock()
	s.security.logins[ip] = append(s.security.logins[ip], time.Now())
	n := len(s.security.logins[ip])
	s.security.mu.Unlock()
	if n == loginLimit {
		s.send(context.WithoutCancel(r.Context()), notify.Message{Kind: model.NotifySecurity, Title: "Many failed sign-ins to Orbit", URL: "/activity", Topic: "orbit-logins:" + ip,
			Body: fmt.Sprintf("%d attempts from %s, the last one for %s. Orbit refuses more for a few minutes.", n, ip, email)})
	}
}

// ---------- reading ----------

type securitySummary struct {
	DeviceID  string         `json:"device_id"`
	Supported bool           `json:"supported"`
	CheckedAt *time.Time     `json:"checked_at,omitempty"`
	Score     int            `json:"score"`
	Grade     string         `json:"grade"` // empty without a report
	Counts    map[string]int `json:"counts"`
	Unchecked int            `json:"unchecked"`
	PolicyID  string         `json:"policy_id,omitempty"`
	Drift     int            `json:"drift"`
	Helper    string         `json:"helper"` // none, off, on or error
	SSHKeys   bool           `json:"ssh_keys"`
	ChangeID  string         `json:"change_id,omitempty"`
	Change    string         `json:"change_status,omitempty"`
	Top       []string       `json:"top"` // the most important findings
}

func (s *Server) handleSecurityOverview(w http.ResponseWriter, r *http.Request) {
	ctx, u := r.Context(), userFromCtx(r)
	devices, err1 := s.store.ListDevices(ctx)
	open, err2 := s.store.OpenSecurityChanges(ctx)
	assigned, err3 := s.store.SecurityAssignments(ctx)
	if err := errors.Join(err1, err2, err3); err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to load the security overview")
		return
	}
	out := []securitySummary{}
	for _, d := range devices {
		if d.IsDemo || !s.permitted(ctx, u, d.ID, model.PermSecurity) {
			continue
		}
		item := securitySummary{DeviceID: d.ID, Supported: d.Capabilities.Security, Counts: map[string]int{}, PolicyID: assigned[d.ID], SSHKeys: d.Capabilities.SSHKeys, Helper: "none", Top: []string{}}
		if rep, err := s.store.SecurityReport(ctx, d.ID); err == nil {
			rating := security.Rate(rep, time.Now())
			item.CheckedAt, item.Score, item.Grade, item.Unchecked = &rep.CollectedAt, rating.Score, rating.Grade, len(rating.Unchecked)
			for _, f := range rating.Findings {
				item.Counts[f.Severity]++
				if len(item.Top) < 3 && f.Severity != security.Info {
					item.Top = append(item.Top, f.Title)
				}
			}
			if _, steps, _, err := s.drift(ctx, d.ID, rep); err == nil {
				item.Drift = len(steps)
			}
			switch h := rep.Helper; {
			case h.Status != nil && h.Status.Enabled:
				item.Helper = "on"
			case h.Status != nil:
				item.Helper = "off"
			case h.Installed:
				item.Helper = "error"
			}
		}
		for _, c := range open {
			if c.DeviceID == d.ID {
				item.ChangeID, item.Change = c.ID, c.Status
			}
		}
		out = append(out, item)
	}
	helper, hasHelper := releases.LoadHelper(s.cfg.ReleaseDir)
	writeJSON(w, http.StatusOK, map[string]any{
		"devices": out, "key_id": s.keyID(), "helper_available": hasHelper, "helper_version": helper.Version,
	})
}

func (s *Server) keyID() string {
	if s.security.signer == nil {
		return ""
	}
	return s.security.signer.KeyID()
}

func (s *Server) securityDevice(w http.ResponseWriter, r *http.Request) (model.Device, bool) {
	dev, err := s.store.GetDevice(r.Context(), r.PathValue("id"))
	switch {
	case errors.Is(err, store.ErrNotFound):
		writeError(w, http.StatusNotFound, "not_found", "Device not found")
	case err != nil:
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to load device")
	case dev.IsDemo:
		writeError(w, http.StatusUnprocessableEntity, "demo_device", "This is a demo device.")
	default:
		return dev, true
	}
	return dev, false
}

func (s *Server) handleDeviceSecurity(w http.ResponseWriter, r *http.Request) {
	dev, ok := s.securityDevice(w, r)
	if !ok {
		return
	}
	changes, err := s.store.SecurityChanges(r.Context(), dev.ID, 10)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to load the changes")
		return
	}
	_, hasHelper := releases.LoadHelper(s.cfg.ReleaseDir)
	out := map[string]any{"supported": dev.Capabilities.Security, "ssh_keys": dev.Capabilities.SSHKeys, "changes": changes, "key_id": s.keyID(), "helper_available": hasHelper, "report": nil}
	rep, err := s.store.SecurityReport(r.Context(), dev.ID)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to load the report")
		return
	}
	if err == nil {
		policy, steps, fix, err := s.drift(r.Context(), dev.ID, rep)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal_error", "Failed to compare the profile")
			return
		}
		if steps == nil {
			steps = []security.Step{}
		}
		out["report"], out["rating"] = rep, security.Rate(rep, time.Now())
		out["policy"], out["drift"], out["drift_fix"] = policy, steps, fix
		out["modes"] = map[string]any{"ssh": s.modeFor(rep, "ssh"), "firewall": s.modeFor(rep, "firewall")}
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleSecurityScan(w http.ResponseWriter, r *http.Request) {
	dev, ok := s.securityDevice(w, r)
	if !ok {
		return
	}
	if !dev.Capabilities.Security {
		writeError(w, http.StatusUnprocessableEntity, "not_supported", "The agent on this device is too old for this. Update it first.")
		return
	}
	if !s.hub.IsAgentConnected(dev.ID) {
		writeError(w, http.StatusConflict, "device_offline", "The device is offline")
		return
	}
	if _, err := s.scan(context.WithoutCancel(r.Context()), dev); errors.Is(err, errScanning) {
		writeError(w, http.StatusConflict, "busy", "The device is already being checked")
		return
	} else if err != nil {
		writeError(w, http.StatusGatewayTimeout, "no_answer", "The device did not answer: "+err.Error())
		return
	}
	s.handleDeviceSecurity(w, r)
}

// ---------- profiles ----------

func (s *Server) handleListPolicies(w http.ResponseWriter, r *http.Request) {
	list, err := s.store.SecurityPolicies(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to load the profiles")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"policies": list})
}

func (s *Server) savePolicy(w http.ResponseWriter, r *http.Request, id string, status int) {
	var req struct {
		Name        string          `json:"name"`
		Description string          `json:"description"`
		Settings    security.Change `json:"settings"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_body", "Invalid JSON payload")
		return
	}
	name := strings.TrimSpace(req.Name)
	if name == "" || len(name) > 60 || len(req.Description) > 300 {
		writeError(w, http.StatusBadRequest, "invalid_name", "The name must have 1 to 60 characters")
		return
	}
	nameRules(&req.Settings)
	if err := req.Settings.Validate(); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_settings", err.Error())
		return
	}
	p := security.Policy{ID: id, Name: name, Description: strings.TrimSpace(req.Description), Settings: req.Settings}
	if err := s.store.SaveSecurityPolicy(r.Context(), p); err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to save the profile")
		return
	}
	s.auditSecurity(r, "", "security.policy_saved", "security_policy", id, map[string]any{"name": name, "settings": req.Settings})
	s.hub.Broadcast("security.updated", map[string]string{"part": "policies"})
	writeJSON(w, status, map[string]any{"id": id})
}

func (s *Server) handleCreatePolicy(w http.ResponseWriter, r *http.Request) {
	s.savePolicy(w, r, auth.GenerateID("pol"), http.StatusCreated)
}

// policy finds a profile; stored means a built-in one does not count.
func (s *Server) policy(w http.ResponseWriter, r *http.Request, stored bool) (security.Policy, bool) {
	list, err := s.store.SecurityPolicies(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to load the profiles")
		return security.Policy{}, false
	}
	i := slices.IndexFunc(list, func(p security.Policy) bool { return p.ID == r.PathValue("id") })
	if i < 0 {
		writeError(w, http.StatusNotFound, "not_found", "Profile not found")
		return security.Policy{}, false
	}
	if stored && list[i].BuiltIn {
		writeError(w, http.StatusConflict, "built_in", "This profile comes with Orbit. Make a copy to change it.")
		return security.Policy{}, false
	}
	return list[i], true
}

func (s *Server) handleUpdatePolicySettings(w http.ResponseWriter, r *http.Request) {
	if p, ok := s.policy(w, r, true); ok {
		s.savePolicy(w, r, p.ID, http.StatusOK)
	}
}

func (s *Server) handleDeletePolicy(w http.ResponseWriter, r *http.Request) {
	p, ok := s.policy(w, r, true)
	if !ok {
		return
	}
	if err := s.store.DeleteSecurityPolicy(r.Context(), p.ID); err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to delete the profile")
		return
	}
	s.auditSecurity(r, "", "security.policy_deleted", "security_policy", p.ID, map[string]any{"name": p.Name})
	s.hub.Broadcast("security.updated", map[string]string{"part": "policies"})
	w.WriteHeader(http.StatusNoContent)
}

// handleAssignPolicy says which devices a profile is for. That changes nothing
// on them: Orbit shows the differences, and a person applies them.
func (s *Server) handleAssignPolicy(w http.ResponseWriter, r *http.Request) {
	p, ok := s.policy(w, r, false)
	if !ok {
		return
	}
	var req struct {
		DeviceIDs []string `json:"device_ids"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_body", "Invalid JSON payload")
		return
	}
	// Devices that keep the profile and those that lose it count too.
	for _, id := range append(slices.Clone(req.DeviceIDs), p.DeviceIDs...) {
		if dev, err := s.store.GetDevice(r.Context(), id); err != nil || dev.IsDemo {
			writeError(w, http.StatusNotFound, "not_found", "Device not found")
			return
		}
		if slices.Contains(req.DeviceIDs, id) != slices.Contains(p.DeviceIDs, id) && !s.allowed(w, r, userFromCtx(r), id, model.PermSecurity) {
			return
		}
	}
	if err := s.store.AssignSecurityPolicy(r.Context(), p.ID, req.DeviceIDs); err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to assign the profile")
		return
	}
	s.auditSecurity(r, "", "security.policy_assigned", "security_policy", p.ID, map[string]any{"name": p.Name, "devices": req.DeviceIDs})
	s.hub.Broadcast("security.updated", map[string]string{"part": "policies"})
	w.WriteHeader(http.StatusNoContent)
}

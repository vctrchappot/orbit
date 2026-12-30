package api

// The Service API lets other systems run workloads here. This file decides who
// may do what; contracts/service-api/v1.yaml is the contract. A service account
// has no session and no role, so nothing outside /api/service/v1 knows it.

import (
	"context"
	"errors"
	"maps"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/vctr/compute-hub/services/core/internal/audit"
	"github.com/vctr/compute-hub/services/core/internal/auth"
	"github.com/vctr/compute-hub/services/core/internal/model"
	"github.com/vctr/compute-hub/services/core/internal/store"
)

// ServiceAPIVersion is info.version of the contract.
const ServiceAPIVersion = "1.0.0"

const (
	serviceBase = "/api/service/v1"
	// serviceRate is how many requests an account may make in a minute.
	serviceRate = 600
)

type serviceState struct {
	calls      *attempts  // by account
	guesses    *attempts  // by address; also how often a refusal of an account is noted
	registries sync.Mutex // one change of who owns a login at a time
	blueprints sync.Mutex // one proposal at a time, so that the limit holds
}

func newServiceState() *serviceState {
	return &serviceState{calls: newAttempts(serviceRate, time.Minute), guesses: newAttempts(20, 5*time.Minute)}
}

// serviceCaller is who sent a request to the Service API.
type serviceCaller struct {
	account    model.ServiceAccount
	credential model.ServiceCredential
	sponsor    model.User
	request    string
}

const serviceCtxKey ctxKey = "service_caller"

// serviceFrom is nil for requests of people.
func serviceFrom(r *http.Request) *serviceCaller {
	c, _ := r.Context().Value(serviceCtxKey).(*serviceCaller)
	return c
}

// sign makes an audit entry one of the account. People's entries stay as they are.
func (c *serviceCaller) sign(e *audit.Entry) {
	if c == nil {
		return
	}
	e.ActorUserID, e.ActorEmail, e.ActorType, e.ServiceAccountID = nil, c.account.Name, "service", c.account.ID
	e.Details = maps.Clone(e.Details)
	if e.Details == nil {
		e.Details = map[string]any{}
	}
	e.Details["request_id"], e.Details["token_prefix"] = c.request, c.credential.Prefix
}

func actorName(r *http.Request) string {
	if c := serviceFrom(r); c != nil {
		return "service:" + c.account.Name
	}
	return userFromCtx(r).Email
}

// ---------- errors ----------

// serviceErrors are the codes of the contract with their only status.
var serviceErrors = map[string]int{
	"invalid_request": 400, "confirmation_required": 400,
	"unauthorized":         401,
	"service_api_disabled": 403, "account_disabled": 403, "network_denied": 403, "scope_denied": 403, "access_denied": 403,
	"not_found":      404,
	"already_exists": 409, "blueprint_not_approved": 409, "quota_exceeded": 409, "node_offline": 409, "node_not_ready": 409, "no_capacity": 409,
	"busy": 409, "not_running": 409, "no_change": 409, "not_an_update": 409, "registry_conflict": 409, "refused_by_node": 409, "conflict": 409,
	"revision_mismatch": 412,
	"rate_limited":      429,
	"internal_error":    500,
	"node_error":        502,
	"node_timeout":      504,
}

// serviceCodes translates what the shared handlers say. It keeps the contract
// stable while the dashboard's own codes change.
var serviceCodes = map[string]string{
	"not_set_up": "node_not_ready", "not_allowed": "node_not_ready", "not_ready": "node_not_ready", "own_images_off": "node_not_ready", "agent_too_old": "node_not_ready",
	"device_offline": "node_offline", "no_room": "no_capacity",
	"being_updated": "busy", "being_removed": "busy", "changed_meanwhile": "busy",
	"up_to_date":     "no_change",
	"backup_refused": "refused_by_node", "registry_refused": "refused_by_node", "image_unknown": "refused_by_node",
	"secrets_failed": "node_error", "no_logs": "node_error", "no_answer": "node_timeout",
}

// serviceWriter gives every error the form of the contract, also those of handlers
// that the dashboard uses too.
type serviceWriter struct {
	http.ResponseWriter
	request string
}

func (w *serviceWriter) fail(status int, code, message string) {
	if _, known := serviceErrors[code]; !known {
		code = serviceCodes[code]
	}
	if code == "" {
		switch {
		case status == http.StatusNotFound:
			code = "not_found"
		case status == http.StatusConflict:
			code = "conflict"
		case status >= 500:
			code = "internal_error"
		default:
			code = "invalid_request"
		}
	}
	writeJSON(w.ResponseWriter, serviceErrors[code], map[string]any{"error": map[string]string{"code": code, "message": message, "request_id": w.request}})
}

// ---------- who may do what ----------

// serviceNetworks are the only ones that an account can be opened to.
var serviceNetworks = []netip.Prefix{
	netip.MustParsePrefix("127.0.0.0/8"), netip.MustParsePrefix("::1/128"),
	netip.MustParsePrefix("100.64.0.0/10"), netip.MustParsePrefix("fd7a:115c:a1e0::/48"),
}

func serviceNetwork(s string) (netip.Prefix, bool) {
	p, err := netip.ParsePrefix(strings.TrimSpace(s))
	if err != nil {
		addr, err := netip.ParseAddr(strings.TrimSpace(s))
		if err != nil || addr.Zone() != "" {
			return p, false
		}
		p = netip.PrefixFrom(addr, addr.BitLen())
	}
	p = p.Masked()
	return p, slices.ContainsFunc(serviceNetworks, func(n netip.Prefix) bool { return n.Bits() <= p.Bits() && n.Contains(p.Addr()) })
}

// callsFrom reports whether the request comes from one of the networks. A
// forwarded address that cannot be read is no reason to believe the forwarder's.
func callsFrom(r *http.Request, networks []string) bool {
	if fwd := r.Header.Values("X-Forwarded-For"); len(fwd) > 0 {
		parts := strings.Split(fwd[len(fwd)-1], ",")
		if len(fwd) > 1 || net.ParseIP(strings.TrimSpace(parts[len(parts)-1])) == nil {
			return false
		}
	}
	ip, err := netip.ParseAddr(audit.ClientIP(r))
	if err != nil {
		return false
	}
	return slices.ContainsFunc(networks, func(s string) bool {
		n, ok := serviceNetwork(s)
		return ok && n.Contains(ip.Unmap())
	})
}

// requireService lets a request through when the credential, the account, its
// sponsor, the caller's network and the scope all allow it. An empty scope is for
// what every account may do.
func (s *Server) requireService(scope string, next http.HandlerFunc) http.HandlerFunc {
	return func(rw http.ResponseWriter, r *http.Request) {
		w := &serviceWriter{ResponseWriter: rw, request: auth.GenerateID("req")}
		w.Header().Set("Orbit-Request-Id", w.request)
		w.Header().Set("Cache-Control", "no-store")

		token, bearer := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		token = strings.TrimSpace(token)
		err := store.ErrNotFound
		c := &serviceCaller{request: w.request}
		// Browsers have no business here.
		if bearer && strings.HasPrefix(token, "chv_") && r.Header.Get("Origin") == "" {
			c.account, c.credential, err = s.store.AuthenticateService(r.Context(), auth.HashToken(token))
		}
		if errors.Is(err, store.ErrNotFound) {
			if _, ok := s.services.guesses.begin(audit.ClientIP(r)); !ok {
				w.Header().Set("Retry-After", "300")
				writeError(w, http.StatusTooManyRequests, "rate_limited", "Too many failed attempts. Wait a few minutes.")
				return
			}
			s.audit.Record(r.Context(), audit.Entry{ActorType: "service", Action: "service.auth_failed", ResourceType: "endpoint", ResourceID: r.Method + " " + r.URL.Path,
				Outcome: "denied", IPAddress: audit.ClientIP(r), UserAgent: r.UserAgent(), Details: map[string]any{"request_id": w.request}})
			w.Header().Set("WWW-Authenticate", `Bearer realm="orbit-service"`)
			writeError(w, http.StatusUnauthorized, "unauthorized", "This needs a valid credential of a service account")
			return
		}
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal_error", "Failed to check the credential")
			return
		}
		if _, ok := s.services.calls.begin(c.account.ID); !ok {
			w.Header().Set("Retry-After", "60")
			writeError(w, http.StatusTooManyRequests, "rate_limited", "An account may make "+strconv.Itoa(serviceRate)+" requests a minute")
			return
		}
		r = r.WithContext(context.WithValue(r.Context(), serviceCtxKey, c))
		enabled, err := s.store.ServiceAPIEnabled(r.Context())
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal_error", "Failed to load the settings")
			return
		}
		sponsor, err := s.store.GetUser(r.Context(), c.account.SponsorID)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusInternalServerError, "internal_error", "Failed to load the account")
			return
		}
		c.sponsor = sponsor
		switch {
		case !enabled:
			s.denyService(w, r, "service_api_disabled", "The Service API is turned off in Orbit", nil)
		case c.account.Disabled:
			s.denyService(w, r, "account_disabled", "This service account is disabled", nil)
		case err != nil || sponsor.Disabled || !sponsor.Role.Allows(model.RoleAdmin):
			s.denyService(w, r, "account_disabled", "Nobody vouches for this service account any more. An administrator has to save it again.", nil)
		case !callsFrom(r, c.account.Networks):
			s.denyService(w, r, "network_denied", "This account may not be used from here", nil)
		case scope != "" && !c.account.Has(scope):
			s.denyService(w, r, "scope_denied", "This account lacks the scope "+scope, map[string]any{"scope": scope})
		default:
			next(w, r)
		}
	}
}

func (s *Server) denyService(w http.ResponseWriter, r *http.Request, code, message string, details map[string]any) {
	details = maps.Clone(details)
	if details == nil {
		details = map[string]any{}
	}
	details["reason"] = code
	entry := audit.Entry{Action: "service.denied", ResourceType: "endpoint", ResourceID: r.Method + " " + r.URL.Path, Outcome: "denied",
		IPAddress: audit.ClientIP(r), UserAgent: r.UserAgent(), Details: details}
	c := serviceFrom(r)
	c.sign(&entry)
	// A service that keeps asking must not fill the audit log.
	if _, ok := s.services.guesses.begin(c.account.ID + " " + code); ok {
		s.audit.Record(r.Context(), entry)
	}
	writeError(w, http.StatusForbidden, code, message)
}

// mayUse reports whether the account was given the device and its sponsor may
// still manage it.
func (s *Server) mayUse(ctx context.Context, c *serviceCaller, deviceID string) (given, permitted bool) {
	return slices.Contains(c.account.Devices, deviceID),
		s.permitted(ctx, c.sponsor, deviceID, model.PermManage) && s.permitted(ctx, c.sponsor, deviceID, model.PermServices)
}

// serviceNode loads a device that the account may use, or answers for the caller.
func (s *Server) serviceNode(w http.ResponseWriter, r *http.Request, id string) (model.Device, bool) {
	given, permitted := s.mayUse(r.Context(), serviceFrom(r), id)
	dev, err := s.store.GetDevice(r.Context(), id)
	switch {
	case !given || errors.Is(err, store.ErrNotFound):
		writeError(w, http.StatusNotFound, "not_found", "There is no such node for this account")
	case err != nil:
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to load the node")
	case !permitted:
		s.denyService(w, r, "access_denied", "An access rule in Orbit does not allow this node", map[string]any{"node": id})
	default:
		return dev, true
	}
	return model.Device{}, false
}

// serviceMayChange is asked wherever a workload is loaded for a request: a service
// only gets its own, and with If-Match only as it saw it. People get all.
func serviceMayChange(w http.ResponseWriter, r *http.Request, row store.WorkloadRow) bool {
	c := serviceFrom(r)
	if c == nil {
		return true
	}
	if row.ServiceAccountID != c.account.ID {
		writeError(w, http.StatusNotFound, "not_found", "Workload not found")
		return false
	}
	want := strings.Trim(strings.TrimSpace(r.Header.Get("If-Match")), `"`)
	if want == "" || want == "*" || r.Method == http.MethodGet {
		return true
	}
	revision, err := strconv.ParseInt(want, 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "If-Match has to be the revision of the workload")
		return false
	}
	if revision != row.Revision {
		writeError(w, http.StatusPreconditionFailed, "revision_mismatch", "The workload has the revision "+strconv.FormatInt(row.Revision, 10)+" by now")
		return false
	}
	return true
}

// ---------- quota ----------

type quotaUse struct {
	Workloads int     `json:"workloads"`
	MemoryMB  int     `json:"memory_mb"`
	CPUs      float64 `json:"cpus"`
	PIDs      int     `json:"pids"`
	Ports     int     `json:"ports"`
	DataMB    int     `json:"data_mb"`
}

// quotaUsed adds up what workloads reserve, also stopped ones. Of kept data only
// the entry counts. The size of the data is what devices report right now.
func (s *Server) quotaUsed(rows []store.WorkloadRow) (use quotaUse) {
	var bytes int64
	s.workloads.mu.Lock()
	defer s.workloads.mu.Unlock()
	for _, row := range rows {
		use.Workloads++
		for _, e := range s.workloads.reports[row.DeviceID].Workloads {
			if e.ID == row.ID && e.DataBytes != nil {
				bytes += *e.DataBytes
			}
		}
		if !row.KeptAt.IsZero() {
			continue
		}
		for _, c := range row.Containers {
			use.MemoryMB += c.MemoryMB
			use.CPUs += c.CPUs
			use.PIDs += c.PIDs
		}
		use.Ports += len(row.Access)
	}
	use.DataMB = int(bytes >> 20)
	return use
}

// withinQuota checks the account as if row were saved, or answers for the caller.
// Call it while holding the lock for changes. Changing the settings of what runs is
// possible with too much data, because that can be what helps.
func (s *Server) withinQuota(w http.ResponseWriter, r *http.Request, row store.WorkloadRow, countData bool) bool {
	c := serviceFrom(r)
	rows, err := s.store.ListServiceWorkloads(r.Context(), c.account.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to load the workloads")
		return false
	}
	rows = slices.DeleteFunc(rows, func(o store.WorkloadRow) bool { return o.ID == row.ID })
	row.KeptAt = time.Time{}
	use, q := s.quotaUsed(append(rows, row)), c.account.Quota
	number := func(n float64) string { return strconv.FormatFloat(n, 'f', -1, 64) }
	for _, l := range []struct {
		what       string
		need, have float64
	}{
		{"workloads", float64(use.Workloads), float64(q.Workloads)},
		{"MB of memory", float64(use.MemoryMB), float64(q.MemoryMB)},
		{"processor cores", use.CPUs, q.CPUs},
		{"processes", float64(use.PIDs), float64(q.PIDs)},
		{"endpoints", float64(use.Ports), float64(q.Ports)},
	} {
		if l.need > l.have+1e-6 { // sums of 0.1 are never exact
			writeError(w, http.StatusConflict, "quota_exceeded", "The quota of this account allows "+number(l.have)+" "+l.what+"; this would need "+number(l.need))
			return false
		}
	}
	return !countData || s.withinData(w, use, q)
}

func (s *Server) withinData(w http.ResponseWriter, use quotaUse, q model.ServiceQuota) bool {
	if use.DataMB <= q.DataMB {
		return true
	}
	writeError(w, http.StatusConflict, "quota_exceeded", "The workloads of this account keep "+strconv.Itoa(use.DataMB)+" MB of data; its quota allows "+strconv.Itoa(q.DataMB)+" MB")
	return false
}

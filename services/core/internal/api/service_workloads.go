package api

// The handlers of the Service API. What changes a workload goes through the same
// functions as the dashboard, so that both hold to the same checks.

import (
	"cmp"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/vctr/compute-hub/services/core/internal/model"
	"github.com/vctr/compute-hub/services/core/internal/store"
	"github.com/vctr/compute-hub/services/core/internal/workloads"
)

type serviceRoute struct {
	method, path string
	// scope is what the account needs; empty means every account may do it.
	scope  string
	handle http.HandlerFunc
}

// serviceRoutes is the whole Service API. A test compares it with the contract.
func (s *Server) serviceRoutes() []serviceRoute {
	return []serviceRoute{
		{"GET", "/service", "", s.handleService},
		{"DELETE", "/credential", "", s.handleRevokeOwnCredential},

		{"GET", "/nodes", "nodes:read", s.handleServiceNodes},
		{"GET", "/nodes/{node}", "nodes:read", s.handleServiceNode},
		{"POST", "/placements", "nodes:read", s.handleServicePlacements},

		{"GET", "/blueprints", "blueprints:read", s.handleServiceBlueprints},
		{"POST", "/blueprints", "blueprints:propose", s.handleProposeBlueprint},
		{"GET", "/blueprints/{blueprint}", "blueprints:read", s.handleServiceBlueprint},
		{"DELETE", "/blueprints/{blueprint}", "blueprints:propose", s.handleWithdrawBlueprint},

		{"GET", "/workloads", "workloads:read", s.handleServiceWorkloads},
		{"POST", "/workloads", "workloads:deploy", s.handleDeploy},
		{"GET", "/workloads/{workload}", "workloads:read", s.owned(s.handleServiceWorkload)},
		{"PUT", "/workloads/{workload}", "workloads:deploy", s.owned(s.handleServiceChange)},
		{"DELETE", "/workloads/{workload}", "workloads:delete", s.owned(s.handleServiceRemove)},
		{"PUT", "/workloads/{workload}/secrets", "secrets:write", s.owned(s.handleServiceSecrets)},

		{"POST", "/workloads/{workload}/start", "workloads:operate", s.owned(s.handleServiceStart)},
		{"POST", "/workloads/{workload}/stop", "workloads:operate", s.owned(s.handleServiceStop)},
		{"POST", "/workloads/{workload}/restart", "workloads:operate", s.owned(s.handleServiceRestart)},
		{"POST", "/workloads/{workload}/update", "workloads:deploy", s.owned(s.handleServiceUpdate)},
		{"POST", "/workloads/{workload}/rollback", "workloads:deploy", s.owned(s.handleServiceRollback)},

		{"GET", "/kept-workloads", "workloads:read", s.handleServiceKept},
		{"DELETE", "/kept-workloads/{workload}", "workloads:delete", s.ownedKept(s.handleDeleteKept)},
		{"POST", "/kept-workloads/{workload}/restore", "workloads:deploy", s.ownedKept(s.handleServiceBringBack)},

		{"GET", "/workloads/{workload}/metrics", "metrics:read", s.owned(s.handleServiceMetrics)},
		{"GET", "/workloads/{workload}/logs", "logs:read", s.owned(s.handleWorkloadLogs)},
		{"GET", "/events", "events:read", s.handleServiceEvents},

		{"PUT", "/workloads/{workload}/backup-schedule", "backups:write", s.owned(s.handleServiceBackupPlan)},
		{"GET", "/workloads/{workload}/backups", "backups:read", s.owned(s.handleServiceBackups)},
		{"POST", "/workloads/{workload}/backups", "backups:write", s.owned(s.handleServiceBackUp)},
		{"DELETE", "/workloads/{workload}/backups/{backup}", "backups:delete", s.owned(s.backupAction("delete", "workload.backup_deleted", "Deleting a backup"))},
		{"POST", "/workloads/{workload}/backups/{backup}/test", "backups:write", s.owned(s.backupAction("test", "workload.backup_tested", ""))},
		{"POST", "/workloads/{workload}/backups/{backup}/restore", "backups:restore", s.owned(s.backupAction("restore", "workload.restored", "Replacing the data with a backup"))},

		{"GET", "/nodes/{node}/registries", "registries:manage", s.handleServiceRegistries},
		{"PUT", "/nodes/{node}/registries/{host}", "registries:manage", s.handleServiceSaveRegistry},
		{"DELETE", "/nodes/{node}/registries/{host}", "registries:manage", s.handleServiceDeleteRegistry},
	}
}

func (s *Server) registerServiceRoutes() {
	for _, rt := range s.serviceRoutes() {
		s.mux.HandleFunc(rt.method+" "+serviceBase+rt.path, s.requireService(rt.scope, rt.handle))
	}
	s.mux.HandleFunc(serviceBase+"/", s.requireService("", func(w http.ResponseWriter, _ *http.Request) {
		writeError(w, http.StatusNotFound, "not_found", "The Service API has no such endpoint")
	}))
}

// ---------- loading ----------

// owned finds the device of a workload of the account, so that the handler can
// work as if the device were part of the path.
func (s *Server) owned(next http.HandlerFunc) http.HandlerFunc { return s.ownedRow(false, next) }

func (s *Server) ownedKept(next http.HandlerFunc) http.HandlerFunc { return s.ownedRow(true, next) }

func (s *Server) ownedRow(kept bool, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		rows, err := s.store.ListServiceWorkloads(r.Context(), serviceFrom(r).account.ID)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal_error", "Failed to load the workloads")
			return
		}
		i := slices.IndexFunc(rows, func(o store.WorkloadRow) bool { return o.ID == r.PathValue("workload") && o.KeptAt.IsZero() != kept })
		if i < 0 {
			writeError(w, http.StatusNotFound, "not_found", "Workload not found")
			return
		}
		if _, ok := s.serviceNode(w, r, rows[i].DeviceID); !ok {
			return
		}
		r.SetPathValue("id", rows[i].DeviceID)
		next(w, r)
	}
}

// visible are the workloads of the account on nodes that it may use now.
func (s *Server) visible(w http.ResponseWriter, r *http.Request, kept bool) ([]store.WorkloadRow, bool) {
	c := serviceFrom(r)
	rows, err := s.store.ListServiceWorkloads(r.Context(), c.account.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to load the workloads")
		return nil, false
	}
	may := map[string]bool{}
	for _, id := range c.account.Devices {
		given, permitted := s.mayUse(r.Context(), c, id)
		may[id] = given && permitted
	}
	return slices.DeleteFunc(rows, func(o store.WorkloadRow) bool { return o.KeptAt.IsZero() == kept || !may[o.DeviceID] }), true
}

// servicePage cuts a list by limit and cursor. It sorts by a key that never changes,
// so that nothing is skipped or doubled when the list changes meanwhile.
func servicePage[T any](w http.ResponseWriter, r *http.Request, list []T, key func(T) string, newestFirst bool) (page []T, next *string, ok bool) {
	limit, ok := serviceLimit(w, r)
	if !ok {
		return nil, nil, false
	}
	after := r.URL.Query().Get("cursor")
	list = slices.Clone(list)
	order := func(a, b string) int {
		if newestFirst {
			a, b = b, a
		}
		return cmp.Compare(a, b)
	}
	slices.SortFunc(list, func(a, b T) int { return order(key(a), key(b)) })
	if after != "" {
		list = slices.DeleteFunc(list, func(v T) bool { return order(key(v), after) <= 0 })
	}
	if len(list) > limit {
		list = list[:limit]
		last := key(list[limit-1])
		next = &last
	}
	return list, next, true
}

func serviceLimit(w http.ResponseWriter, r *http.Request) (int, bool) {
	raw := r.URL.Query().Get("limit")
	if raw == "" {
		return 50, true
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 1 || n > 200 {
		writeError(w, http.StatusBadRequest, "invalid_request", "limit must be 1 to 200")
		return 0, false
	}
	return n, true
}

func serviceBody(w http.ResponseWriter, r *http.Request, out any) bool {
	if err := decodeJSON(r, out); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "The body is not as the contract says: "+err.Error())
		return false
	}
	return true
}

func confirmedField(w http.ResponseWriter, confirm bool, what string) bool {
	if !confirm {
		writeError(w, http.StatusBadRequest, "confirmation_required", what+" requires confirm=true")
	}
	return confirm
}

// ---------- the account ----------

func (s *Server) handleService(w http.ResponseWriter, r *http.Request) {
	c := serviceFrom(r)
	rows, err := s.store.ListServiceWorkloads(r.Context(), c.account.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to load the workloads")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"api_version": ServiceAPIVersion, "orbit_version": s.cfg.Version,
		"account": map[string]any{"id": c.account.ID, "name": c.account.Name, "scopes": c.account.Scopes, "credential_expires_at": c.credential.ExpiresAt},
		"quota":   c.account.Quota, "usage": s.quotaUsed(rows)})
}

func (s *Server) handleRevokeOwnCredential(w http.ResponseWriter, r *http.Request) {
	if !confirmed(w, r, "Revoking the credential") {
		return
	}
	c := serviceFrom(r)
	if err := s.store.RevokeServiceCredential(r.Context(), c.account.ID, c.credential.ID); err != nil && !errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to revoke the credential")
		return
	}
	s.auditSecurity(r, "", "service_credential.revoked", "service_credential", c.credential.ID, nil)
	s.servicesChanged()
	w.WriteHeader(http.StatusNoContent)
}

// ---------- nodes ----------

type serviceNodeView struct {
	ID           string   `json:"id"`
	Name         string   `json:"name"`
	Status       string   `json:"status"`
	Message      string   `json:"message,omitempty"`
	Labels       []string `json:"labels"`
	Architecture string   `json:"architecture,omitempty"`
	CPUs         int      `json:"cpus,omitempty"`
	CPUPercent   *float64 `json:"cpu_percent,omitempty"`
	MemoryMB     int      `json:"memory_mb,omitempty"`
	MemoryFreeMB *int     `json:"memory_free_mb,omitempty"`
	DiskFreeMB   int64    `json:"disk_free_mb,omitempty"`
	Features     []string `json:"features"`
}

func (s *Server) viewNode(r *http.Request, dev model.Device) (serviceNodeView, error) {
	account, err := s.workloadAccount(r.Context(), dev)
	list, listErr := s.store.ListWorkloads(r.Context(), dev.ID)
	v := serviceNodeView{ID: dev.ID, Name: dev.Name, Status: "ready", Labels: append([]string{}, dev.Tags...), Architecture: account.Arch, CPUs: account.CPUs,
		MemoryMB: account.MemoryMB, DiskFreeMB: account.DiskFreeMB, Features: account.Features}
	if account.Online {
		free := max(account.MemoryMB-runningMB(list), 0)
		v.MemoryFreeMB = &free
		if dev.Metrics != nil {
			v.CPUPercent = dev.Metrics.CPUUsagePercent
		}
	}
	code, why := account.blocked(true)
	if code != "" {
		v.Status, v.Message = "not_ready", why
		if code == "device_offline" {
			v.Status = "offline"
		}
	}
	return v, errors.Join(err, listErr)
}

// serviceDevices are the devices that the account may use now, with all the labels.
func (s *Server) serviceDevices(w http.ResponseWriter, r *http.Request, labels []string) ([]model.Device, bool) {
	all, err := s.store.ListDevices(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to load the nodes")
		return nil, false
	}
	return slices.DeleteFunc(all, func(d model.Device) bool {
		given, permitted := s.mayUse(r.Context(), serviceFrom(r), d.ID)
		return !given || !permitted || !hasLabels(d, labels)
	}), true
}

func hasLabels(d model.Device, labels []string) bool {
	return !slices.ContainsFunc(labels, func(l string) bool { return !slices.Contains(d.Tags, strings.ToLower(strings.TrimSpace(l))) })
}

func (s *Server) handleServiceNodes(w http.ResponseWriter, r *http.Request) {
	devices, ok := s.serviceDevices(w, r, nil)
	if !ok {
		return
	}
	out := []serviceNodeView{}
	for _, d := range devices {
		v, err := s.viewNode(r, d)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal_error", "Failed to load the nodes")
			return
		}
		out = append(out, v)
	}
	writeJSON(w, http.StatusOK, map[string]any{"nodes": out})
}

func (s *Server) handleServiceNode(w http.ResponseWriter, r *http.Request) {
	dev, ok := s.serviceNode(w, r, r.PathValue("node"))
	if !ok {
		return
	}
	v, err := s.viewNode(r, dev)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to load the node")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"node": v})
}

// placeService compares the devices of the account for these containers.
func (s *Server) placeService(w http.ResponseWriter, r *http.Request, containers []workloads.Container, labels []string) ([]placementView, bool) {
	devices, ok := s.serviceDevices(w, r, labels)
	if !ok {
		return nil, false
	}
	out := []placementView{}
	for _, d := range devices {
		out = append(out, placementView{DeviceID: d.ID, DeviceName: d.Name})
	}
	s.compare(r.Context(), devices, demandOf(workloads.Workload{Containers: containers}, false), out)
	return out, true
}

func (s *Server) handleServicePlacements(w http.ResponseWriter, r *http.Request) {
	var req struct {
		BlueprintID string            `json:"blueprint_id"`
		Resources   resourceOverrides `json:"resources"`
		NodeLabels  []string          `json:"node_labels"`
	}
	if !serviceBody(w, r, &req) {
		return
	}
	_, spec, ok := s.approvedBlueprint(w, r, req.BlueprintID)
	if !ok {
		return
	}
	spec.Parameters = nil // their answers say nothing about the place
	containers, err := spec.build(nil, req.Resources)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	places, ok := s.placeService(w, r, containers, req.NodeLabels)
	if !ok {
		return
	}
	type view struct {
		NodeID      string `json:"node_id"`
		NodeName    string `json:"node_name"`
		Fits        bool   `json:"fits"`
		Recommended bool   `json:"recommended"`
		Reason      string `json:"reason,omitempty"`
	}
	out := []view{}
	for _, p := range places {
		out = append(out, view{p.DeviceID, p.DeviceName, p.Fits, p.Recommended, p.Reason})
	}
	writeJSON(w, http.StatusOK, map[string]any{"placements": out})
}

// ---------- workloads ----------

type serviceEndpointView struct {
	Name     string `json:"name"`
	Protocol string `json:"protocol"`
	Address  string `json:"address,omitempty"`
	Port     int    `json:"port"`
	Web      bool   `json:"web"`
	Open     bool   `json:"open"`
	Message  string `json:"message,omitempty"`
	Reach    string `json:"reach"`
}

type serviceContainerView struct {
	Name      string             `json:"name"`
	Image     string             `json:"image"`
	Tag       string             `json:"tag,omitempty"`
	Resources blueprintResources `json:"resources"`
	Root      bool               `json:"root"`
	Restart   string             `json:"restart"`
}

type serviceVersionView struct {
	ID     int64             `json:"id"`
	Until  time.Time         `json:"until"`
	Images map[string]string `json:"images"`
}

type serviceUsageView struct {
	Container   string   `json:"container"`
	CPUPercent  *float64 `json:"cpu_percent,omitempty"`
	MemoryBytes int64    `json:"memory_bytes"`
	PIDs        int      `json:"pids"`
	Restarts    int      `json:"restarts"`
	Network     *float64 `json:"network_bytes_per_second,omitempty"`
}

type serviceBackupState struct {
	HasData bool       `json:"has_data"`
	Hour    *int       `json:"hour"`
	LastAt  *time.Time `json:"last_at,omitempty"`
	Problem string     `json:"problem,omitempty"`
	Testing string     `json:"testing,omitempty"`
}

type serviceUpdateEnd struct {
	Succeeded bool      `json:"succeeded"`
	Message   string    `json:"message,omitempty"`
	At        time.Time `json:"at"`
}

type serviceUpdateState struct {
	InProgress bool              `json:"in_progress"`
	Last       *serviceUpdateEnd `json:"last,omitempty"`
}

type serviceWorkload struct {
	ID           string                 `json:"id"`
	Reference    string                 `json:"reference"`
	Name         string                 `json:"name"`
	NodeID       string                 `json:"node_id"`
	BlueprintID  *string                `json:"blueprint_id"`
	Revision     int64                  `json:"revision"`
	DesiredState string                 `json:"desired_state"`
	State        string                 `json:"state"`
	Message      string                 `json:"message,omitempty"`
	CreatedAt    time.Time              `json:"created_at"`
	StartedAt    *time.Time             `json:"started_at,omitempty"`
	Containers   []serviceContainerView `json:"containers"`
	Endpoints    []serviceEndpointView  `json:"endpoints"`
	Backup       serviceBackupState     `json:"backup"`
	Update       serviceUpdateState     `json:"update"`
	Previous     []serviceVersionView   `json:"previous_versions"`
	Usage        []serviceUsageView     `json:"usage"`
	DataBytes    *int64                 `json:"data_bytes,omitempty"`
}

// serviceWorkloadView says what the dashboard shows in the words of the contract.
func (s *Server) serviceWorkloadView(row store.WorkloadRow) serviceWorkload {
	p := s.viewWorkload(row)
	v := serviceWorkload{ID: row.ID, Reference: row.Reference, Name: row.Name, NodeID: row.DeviceID, Revision: row.Revision, DesiredState: row.Wanted, State: p.State, Message: p.Message,
		CreatedAt: row.CreatedAt, StartedAt: p.StartedAt, Containers: []serviceContainerView{}, Endpoints: []serviceEndpointView{}, Previous: []serviceVersionView{}, Usage: []serviceUsageView{},
		Backup: serviceBackupState{p.HasData, p.BackupHour, p.LastBackup, p.BackupProblem, p.Testing}, Update: serviceUpdateState{InProgress: p.Updating}, DataBytes: p.DataBytes}
	if row.BlueprintID != "" {
		v.BlueprintID = &row.BlueprintID
	}
	if u := p.LastUpdate; u != nil {
		v.Update.Last = &serviceUpdateEnd{u.OK, u.Message, u.At}
	}
	for _, c := range p.Containers {
		v.Containers = append(v.Containers, serviceContainerView{c.Name, c.Image, c.Tag, blueprintResources{c.MemoryMB, c.CPUs, c.PIDs}, c.Root, c.Restart})
	}
	for _, a := range p.Access {
		v.Endpoints = append(v.Endpoints, serviceEndpointView{a.Name, a.Protocol, a.Address, a.Port, a.Web, a.Open, a.Message, a.Reach})
	}
	for _, old := range p.Previous {
		images := map[string]string{}
		for name, o := range old.Images {
			images[name] = o.Image
		}
		v.Previous = append(v.Previous, serviceVersionView{old.ID, old.Until, images})
	}
	for _, u := range p.Usage {
		v.Usage = append(v.Usage, serviceUsageView{u.Container, u.CPUPercent, u.MemoryBytes, u.PIDs, u.Restarts, u.NetworkRate})
	}
	return v
}

func (s *Server) handleServiceWorkloads(w http.ResponseWriter, r *http.Request) {
	rows, ok := s.visible(w, r, false)
	if !ok {
		return
	}
	reference, node := r.URL.Query().Get("reference"), r.URL.Query().Get("node_id")
	rows = slices.DeleteFunc(rows, func(o store.WorkloadRow) bool {
		return reference != "" && o.Reference != reference || node != "" && o.DeviceID != node
	})
	page, next, ok := servicePage(w, r, rows, func(o store.WorkloadRow) string { return o.ID }, false)
	if !ok {
		return
	}
	out := []serviceWorkload{}
	for _, row := range page {
		out = append(out, s.serviceWorkloadView(row))
	}
	writeJSON(w, http.StatusOK, map[string]any{"workloads": out, "next_cursor": next})
}

func (s *Server) handleServiceWorkload(w http.ResponseWriter, r *http.Request) {
	if row, ok := s.workload(w, r); ok {
		s.answerWorkload(w, r, http.StatusOK, row)
	}
}

var referenceRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/-]{0,99}$`)

// sameReference answers for the caller when the account has a workload with this
// reference: a repeated request gets what the first one made.
func (s *Server) sameReference(w http.ResponseWriter, r *http.Request, reference, blueprint string) bool {
	rows, err := s.store.ListServiceWorkloads(r.Context(), serviceFrom(r).account.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to load the workloads")
		return true
	}
	i := slices.IndexFunc(rows, func(o store.WorkloadRow) bool { return o.Reference == reference })
	if i < 0 {
		return false
	}
	switch row := rows[i]; {
	case !row.KeptAt.IsZero():
		writeError(w, http.StatusConflict, "already_exists", "The data of a removed workload has this reference. Restore it, or delete the data first.")
	case row.BlueprintID != blueprint || row.Wanted == workloads.Removed:
		writeError(w, http.StatusConflict, "already_exists", "Another workload has this reference")
	default:
		if _, ok := s.serviceNode(w, r, row.DeviceID); ok {
			s.answerWorkload(w, r, http.StatusOK, row)
		}
	}
	return true
}

func (s *Server) handleDeploy(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Reference   string `json:"reference"`
		Name        string `json:"name"`
		BlueprintID string `json:"blueprint_id"`
		Placement   struct {
			NodeID     string   `json:"node_id"`
			NodeLabels []string `json:"node_labels"`
		} `json:"placement"`
		Parameters map[string]string `json:"parameters"`
		Secrets    map[string]string `json:"secrets"`
		Resources  resourceOverrides `json:"resources"`
		BackupHour json.RawMessage   `json:"backup_hour"`
	}
	if !serviceBody(w, r, &req) {
		return
	}
	if !referenceRE.MatchString(req.Reference) {
		writeError(w, http.StatusBadRequest, "invalid_request", "reference needs 1 to 100 letters, digits or . _ : / -")
		return
	}
	in := installation{name: req.Name, reference: req.Reference, blueprint: req.BlueprintID}
	if len(req.BackupHour) > 0 {
		var hour *int
		if err := json.Unmarshal(req.BackupHour, &hour); err != nil || hour != nil && (*hour < 0 || *hour > 23) {
			writeError(w, http.StatusBadRequest, "invalid_request", "backup_hour must be 0 to 23, or null")
			return
		}
		in.backupHour = &hour
	}
	if s.sameReference(w, r, req.Reference, req.BlueprintID) {
		return
	}
	containers, ok := s.fromBlueprint(w, r, &in, req.Parameters, req.Secrets, nil, req.Resources)
	if !ok {
		return
	}
	var dev model.Device
	if id := req.Placement.NodeID; id != "" {
		if dev, ok = s.serviceNode(w, r, id); !ok {
			return
		}
		if !hasLabels(dev, req.Placement.NodeLabels) {
			writeError(w, http.StatusConflict, "no_capacity", "This node does not have all of the labels")
			return
		}
	} else {
		places, ok := s.placeService(w, r, containers, req.Placement.NodeLabels)
		if !ok {
			return
		}
		if len(places) == 0 || !places[0].Fits {
			why := []string{}
			for _, p := range places {
				why = append(why, p.DeviceName+": "+p.Reason)
			}
			writeError(w, http.StatusConflict, "no_capacity", "No node fits. "+cmp.Or(strings.Join(why, " "), "The account has none with these labels."))
			return
		}
		if dev, ok = s.serviceNode(w, r, places[0].DeviceID); !ok {
			return
		}
	}
	s.install(w, r, dev, in)
}

// fromBlueprint fills in an installation. present are the secrets that the device
// has already.
func (s *Server) fromBlueprint(w http.ResponseWriter, r *http.Request, in *installation, parameters, secrets map[string]string, present []string, resources resourceOverrides) ([]workloads.Container, bool) {
	b, spec, ok := s.approvedBlueprint(w, r, in.blueprint)
	if !ok {
		return nil, false
	}
	containers, err := spec.build(parameters, resources)
	if err == nil {
		in.secrets, err = fillSecrets(workloads.Workload{Containers: containers}.SecretNames(), present, secrets)
	}
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return nil, false
	}
	in.details = map[string]any{"blueprint": b.Name + " " + b.Version, "blueprint_id": b.ID, "images": spec.images(), "secrets": slices.Sorted(maps.Keys(in.secrets)), "root_in_container": spec.root()}
	in.build = func(hosts map[int]bool, ports map[workloads.Door]bool) ([]workloads.Container, []workloads.Access, error) {
		access, err := workloads.Connect(containers, spec.ways(), hosts, ports)
		return containers, access, err
	}
	return containers, true
}

func (s *Server) handleServiceChange(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name        *string           `json:"name"`
		BlueprintID string            `json:"blueprint_id"`
		Parameters  map[string]string `json:"parameters"`
		Secrets     map[string]string `json:"secrets"`
		Resources   resourceOverrides `json:"resources"`
		Confirm     bool              `json:"confirm"`
	}
	if !serviceBody(w, r, &req) || !confirmedField(w, req.Confirm, "Changing a workload starts it again and") {
		return
	}
	dev, ok := s.workloadDevice(w, r)
	if !ok {
		return
	}
	row, ok := s.workload(w, r)
	if !ok {
		return
	}
	in := installation{change: row.ID, name: row.Name, blueprint: req.BlueprintID}
	if req.Name != nil {
		in.name = *req.Name
	}
	if _, ok := s.fromBlueprint(w, r, &in, req.Parameters, req.Secrets, row.SecretNames(), req.Resources); ok {
		s.install(w, r, dev, in)
	}
}

func (s *Server) handleServiceRemove(w http.ResponseWriter, r *http.Request) {
	if confirmed(w, r, "Removing a workload") {
		s.remove(w, r, r.URL.Query().Get("delete_data") == "true")
	}
}

func (s *Server) handleServiceStart(w http.ResponseWriter, r *http.Request) {
	if dev, ok := s.workloadDevice(w, r); ok {
		s.changeWanted(w, r, dev, workloads.Running)
	}
}

func (s *Server) handleServiceStop(w http.ResponseWriter, r *http.Request) {
	if !confirmed(w, r, "Stopping a workload") {
		return
	}
	if dev, ok := s.workloadDevice(w, r); ok {
		s.changeWanted(w, r, dev, workloads.Stopped)
	}
}

func (s *Server) handleServiceRestart(w http.ResponseWriter, r *http.Request) {
	if confirmed(w, r, "Restarting a workload") {
		s.startAgain(w, r, nil)
	}
}

func (s *Server) handleServiceSecrets(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Secrets map[string]string `json:"secrets"`
		Confirm bool              `json:"confirm"`
	}
	if !serviceBody(w, r, &req) || !confirmedField(w, req.Confirm, "Changing secrets starts the workload again and") {
		return
	}
	if len(req.Secrets) == 0 {
		writeError(w, http.StatusBadRequest, "invalid_request", "Name at least one secret")
		return
	}
	s.startAgain(w, r, req.Secrets)
}

// startAgain makes the containers start again, with new values of secrets if there are any.
func (s *Server) startAgain(w http.ResponseWriter, r *http.Request, given map[string]string) {
	dev, ok := s.workloadDevice(w, r)
	if !ok {
		return
	}
	s.workloads.change.Lock()
	defer s.workloads.change.Unlock()
	row, ok := s.workload(w, r)
	if !ok || !s.stillApproved(w, r, row) {
		return
	}
	switch {
	case row.Wanted == workloads.Removed:
		writeError(w, http.StatusConflict, "being_removed", "This workload is being removed")
		return
	case row.Update != nil:
		writeError(w, http.StatusConflict, "being_updated", "An update of this workload is not finished yet")
		return
	case given == nil && row.Wanted != workloads.Running:
		writeError(w, http.StatusConflict, "not_running", "This workload is stopped. Start it.")
		return
	}
	action, details := "workload.restarted", map[string]any{"name": row.Name}
	if given != nil {
		names := row.SecretNames()
		secrets, err := fillSecrets(names, names, given)
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
			return
		}
		if _, ok := s.readyAccount(w, r, dev, true); !ok || !s.sendSecrets(w, r, row, secrets) {
			return
		}
		action, details["secrets"] = "workload.secrets_changed", slices.Sorted(maps.Keys(secrets))
	}
	row.Revision++
	row.Edited = row.Revision
	if err := s.store.ChangeWorkload(r.Context(), row); err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to save the change")
		return
	}
	s.auditSecurity(r, dev.ID, action, "workload", row.ID, details)
	s.pushWorkloads(r.Context(), dev.ID)
	s.answerWorkload(w, r, http.StatusAccepted, row)
}

// ---------- updates ----------

// movable loads a workload that can go to other images, with the blueprint that
// its settings come from, or answers for the caller.
func (s *Server) movable(w http.ResponseWriter, r *http.Request) (dev model.Device, row store.WorkloadRow, now blueprintSpec, ok bool) {
	if dev, ok = s.workloadDevice(w, r); !ok {
		return
	}
	if row, ok = s.workload(w, r); !ok {
		return
	}
	if row.BlueprintID == "" {
		writeError(w, http.StatusConflict, "not_an_update", "An administrator changed the settings of this workload. Replace them with a blueprint first.")
		return dev, row, now, false
	}
	if _, now, ok = s.blueprint(w, r, row.BlueprintID); !ok {
		return
	}
	if _, ok = s.readyAccount(w, r, dev, true, workloads.FeatureUpdates); !ok {
		return
	}
	return dev, row, now, updatable(w, row)
}

// move starts the update to the images of a blueprint.
func (s *Server) move(w http.ResponseWriter, r *http.Request, dev model.Device, row store.WorkloadRow, to blueprintSpec, id string, back bool) {
	found := []updateView{}
	for _, c := range row.Containers {
		i := slices.IndexFunc(to.Containers, func(n blueprintContainer) bool { return n.Name == c.Name })
		if i < 0 { // cannot happen, because only the images differ
			writeError(w, http.StatusConflict, "not_an_update", "The blueprint has other containers")
			return
		}
		n := to.Containers[i]
		found = append(found, updateView{Container: c.Name, Tag: n.Tag, Current: c.Image, Newest: n.Image, Available: n.Image != c.Image})
	}
	s.startUpdate(w, r, dev, row, found, nil, back, id)
}

func (s *Server) handleServiceUpdate(w http.ResponseWriter, r *http.Request) {
	var req struct {
		BlueprintID string `json:"blueprint_id"`
		Confirm     bool   `json:"confirm"`
	}
	if !serviceBody(w, r, &req) || !confirmedField(w, req.Confirm, "An update stops the workload for a moment and") {
		return
	}
	b, to, ok := s.approvedBlueprint(w, r, req.BlueprintID)
	if !ok {
		return
	}
	dev, row, now, ok := s.movable(w, r)
	if !ok {
		return
	}
	if !now.onlyImagesDiffer(to) {
		writeError(w, http.StatusConflict, "not_an_update", "This blueprint differs in more than the versions of its images. Change the workload instead.")
		return
	}
	s.move(w, r, dev, row, to, b.ID, false)
}

func (s *Server) handleServiceRollback(w http.ResponseWriter, r *http.Request) {
	var req struct {
		VersionID int64 `json:"version_id"`
		Confirm   bool  `json:"confirm"`
	}
	if !serviceBody(w, r, &req) || !confirmedField(w, req.Confirm, "Going back stops the workload for a moment and") {
		return
	}
	dev, row, now, ok := s.movable(w, r)
	if !ok {
		return
	}
	i := slices.IndexFunc(row.Previous, func(p store.PastVersion) bool { return p.ID == req.VersionID })
	if i < 0 || !fitsAgain(row, row.Previous[i]) {
		writeError(w, http.StatusNotFound, "not_found", "Orbit does not know this version any more")
		return
	}
	list, err := s.store.ListServiceBlueprints(r.Context(), row.ServiceAccountID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to load the blueprints")
		return
	}
	for _, b := range list {
		var spec blueprintSpec
		if b.Status != model.BlueprintApproved || json.Unmarshal(b.Spec, &spec) != nil || !now.onlyImagesDiffer(spec) {
			continue
		}
		if !slices.ContainsFunc(spec.Containers, func(c blueprintContainer) bool { return row.Previous[i].Images[c.Name].Image != c.Image }) {
			s.move(w, r, dev, row, spec, b.ID, true)
			return
		}
	}
	writeError(w, http.StatusConflict, "blueprint_not_approved", "No approved blueprint has the images of this version")
}

// ---------- kept data ----------

func (s *Server) handleServiceKept(w http.ResponseWriter, r *http.Request) {
	rows, ok := s.visible(w, r, true)
	if !ok {
		return
	}
	type view struct {
		ID        string    `json:"id"`
		Reference string    `json:"reference"`
		Name      string    `json:"name"`
		NodeID    string    `json:"node_id"`
		KeptAt    time.Time `json:"kept_at"`
	}
	out := []view{}
	for _, o := range rows {
		out = append(out, view{o.ID, o.Reference, o.Name, o.DeviceID, o.KeptAt})
	}
	writeJSON(w, http.StatusOK, map[string]any{"kept_workloads": out})
}

func (s *Server) handleServiceBringBack(w http.ResponseWriter, r *http.Request) {
	if dev, ok := s.workloadDevice(w, r); ok {
		s.bringBack(w, r, dev)
	}
}

// ---------- monitoring ----------

func (s *Server) handleServiceMetrics(w http.ResponseWriter, r *http.Request) {
	h, ok := s.workloadHistory(w, r)
	if !ok {
		return
	}
	type point struct {
		At        time.Time `json:"at"`
		CPUAvg    float64   `json:"cpu_percent_avg"`
		CPUMax    float64   `json:"cpu_percent_max"`
		MemoryAvg float64   `json:"memory_bytes_avg"`
		MemoryMax float64   `json:"memory_bytes_max"`
		Network   float64   `json:"network_bytes_per_second"`
	}
	points := []point{}
	for _, p := range h.points {
		points = append(points, point{p.Start, p.CPUAvg, p.CPUMax, p.MemoryAvg, p.MemoryMax, p.Network})
	}
	writeJSON(w, http.StatusOK, map[string]any{"range": h.name, "bucket_seconds": int(h.bucket.Seconds()), "from": h.from, "to": h.to, "points": points})
}

// serviceEvents are the audit entries that an account may see, with their names in
// the contract.
var serviceEvents = map[string]string{
	"service_account.changed":    "account.changed",
	"service_credential.created": "credential.created", "service_credential.revoked": "credential.revoked",
	"service_blueprint.proposed": "blueprint.proposed", "service_blueprint.approved": "blueprint.approved", "service_blueprint.rejected": "blueprint.rejected",
	"service_blueprint.revoked": "blueprint.revoked", "service_blueprint.deleted": "blueprint.deleted",
	"workload.installed": "workload.installed", "workload.changed": "workload.changed", "workload.started": "workload.started", "workload.stopped": "workload.stopped",
	"workload.restarted": "workload.restarted", "workload.secrets_changed": "workload.secrets_changed", "workload.removed": "workload.removed",
	"workload.brought_back": "workload.brought_back", "workload.data_deleted": "workload.data_deleted",
	"workload.update_started": "workload.update_started", "workload.updated": "workload.updated", "workload.update_undone": "workload.update_undone",
	"workload.backup_planned": "workload.backup_planned", "workload.backup_made": "workload.backup_made", "workload.backup_tested": "workload.backup_tested",
	"workload.backup_deleted": "workload.backup_deleted", "workload.restored": "workload.restored",
	"workload.exposed": "workload.exposed", "workload.unexposed": "workload.unexposed",
	"workloads.registry_saved": "registry.saved", "workloads.registry_deleted": "registry.deleted",
}

func (s *Server) handleServiceEvents(w http.ResponseWriter, r *http.Request) {
	limit, ok := serviceLimit(w, r)
	if !ok {
		return
	}
	cursor := r.URL.Query().Get("after")
	after := int64(0)
	if cursor != "" {
		var err error
		if after, err = strconv.ParseInt(cursor, 10, 64); err != nil || after < 0 {
			writeError(w, http.StatusBadRequest, "invalid_request", "This is not a cursor of the events")
			return
		}
	}
	list, err := s.store.ServiceEvents(r.Context(), serviceFrom(r).account.ID, after, slices.Sorted(maps.Keys(serviceEvents)), limit)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to load the events")
		return
	}
	type view struct {
		ID         string    `json:"id"`
		At         time.Time `json:"at"`
		Type       string    `json:"type"`
		Actor      string    `json:"actor"`
		Outcome    string    `json:"outcome"`
		ResourceID string    `json:"resource_id,omitempty"`
		NodeID     string    `json:"node_id,omitempty"`
		Message    string    `json:"message,omitempty"`
		RequestID  string    `json:"request_id,omitempty"`
	}
	actors := map[string]string{"user": "person", "mcp": "person", "agent": "node", "service": "service"}
	out := []view{}
	for _, a := range list {
		var d struct {
			Reason    string `json:"reason"`
			RequestID string `json:"request_id"`
		}
		_ = json.Unmarshal(a.Details, &d)
		v := view{ID: strconv.FormatInt(a.ID, 10), At: a.CreatedAt, Type: serviceEvents[a.Action], Actor: cmp.Or(actors[a.ActorType], "system"), Outcome: a.Outcome,
			ResourceID: a.ResourceID, Message: d.Reason, RequestID: d.RequestID}
		if a.DeviceID != nil {
			v.NodeID = *a.DeviceID
		}
		out = append(out, v)
		cursor = v.ID
	}
	writeJSON(w, http.StatusOK, map[string]any{"events": out, "cursor": cursor})
}

// ---------- backups ----------

func (s *Server) handleServiceBackupPlan(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Hour json.RawMessage `json:"hour"`
	}
	if !serviceBody(w, r, &req) {
		return
	}
	var hour *int
	if err := json.Unmarshal(req.Hour, &hour); err != nil || hour != nil && (*hour < 0 || *hour > 23) {
		writeError(w, http.StatusBadRequest, "invalid_request", "hour must be 0 to 23, or null for no daily backup")
		return
	}
	s.planBackup(w, r, hour, http.StatusAccepted)
}

func (s *Server) serviceBackups(w http.ResponseWriter, r *http.Request) ([]workloads.Backup, bool) {
	row, ok := s.workload(w, r)
	if !ok {
		return nil, false
	}
	var res struct {
		Backups []workloads.Backup `json:"backups"`
	}
	ok = s.askBackup(w, r, row, "workload_backups", map[string]string{}, &res)
	return res.Backups, ok
}

func (s *Server) handleServiceBackups(w http.ResponseWriter, r *http.Request) {
	list, ok := s.serviceBackups(w, r)
	if !ok {
		return
	}
	type view struct {
		ID          string            `json:"id"`
		CreatedAt   time.Time         `json:"created_at"`
		Kind        string            `json:"kind"`
		Bytes       int64             `json:"bytes"`
		Images      map[string]string `json:"images,omitempty"`
		TestedAt    *time.Time        `json:"tested_at,omitempty"`
		TestProblem string            `json:"test_problem,omitempty"`
	}
	out := []view{}
	for _, b := range list {
		out = append(out, view{b.ID, b.CreatedAt, b.Kind, b.Bytes, b.Images, b.TestedAt, b.TestProblem})
	}
	writeJSON(w, http.StatusOK, map[string]any{"backups": out})
}

func (s *Server) handleServiceBackUp(w http.ResponseWriter, r *http.Request) {
	if !confirmed(w, r, "A backup stops the workload for a moment and") {
		return
	}
	c := serviceFrom(r)
	rows, err := s.store.ListServiceWorkloads(r.Context(), c.account.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to load the workloads")
		return
	}
	if !s.withinData(w, s.quotaUsed(rows), c.account.Quota) {
		return
	}
	list, ok := s.serviceBackups(w, r)
	if !ok {
		return
	}
	made := 0
	for _, b := range list {
		if b.Kind == workloads.BackupManual {
			made++
		}
	}
	if made >= c.account.Quota.Backups {
		writeError(w, http.StatusConflict, "quota_exceeded", "The quota of this account allows "+strconv.Itoa(c.account.Quota.Backups)+" backups made on request for each workload. Delete one first.")
		return
	}
	s.backupAction("create", "workload.backup_made", "")(w, r)
}

// ---------- registries ----------

func (s *Server) handleServiceRegistries(w http.ResponseWriter, r *http.Request) {
	dev, ok := s.serviceNode(w, r, r.PathValue("node"))
	if !ok {
		return
	}
	list, err := s.store.ServiceRegistries(r.Context(), dev.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to load the logins")
		return
	}
	out := []workloads.Registry{}
	for _, l := range list {
		if l.AccountID == serviceFrom(r).account.ID {
			out = append(out, workloads.Registry{Host: l.Host, Username: l.Username})
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"registries": out})
}

// registryOwner is the account of a login that core knows about, and whether the
// device has any login for this registry.
func (s *Server) registryOwner(w http.ResponseWriter, r *http.Request, deviceID, host string) (owner string, present, ok bool) {
	list, err := s.store.ServiceRegistries(r.Context(), deviceID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to load the logins")
		return "", false, false
	}
	for _, l := range list {
		if l.Host == host {
			return l.AccountID, true, true
		}
	}
	s.workloads.mu.Lock()
	defer s.workloads.mu.Unlock()
	return "", slices.ContainsFunc(s.workloads.reports[deviceID].Registries, func(l workloads.Registry) bool { return l.Host == host }), true
}

func (s *Server) handleServiceSaveRegistry(w http.ResponseWriter, r *http.Request) {
	dev, ok := s.serviceNode(w, r, r.PathValue("node"))
	if !ok {
		return
	}
	var req struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if !serviceBody(w, r, &req) {
		return
	}
	c := serviceFrom(r)
	host, _ := workloads.RegistryHost(r.PathValue("host"))
	list, err := s.store.ListServiceBlueprints(r.Context(), c.account.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to load the blueprints")
		return
	}
	// Otherwise a credential could make the device talk to any server.
	if !slices.ContainsFunc(list, func(b store.ServiceBlueprint) bool {
		var spec blueprintSpec
		return b.Status == model.BlueprintApproved && json.Unmarshal(b.Spec, &spec) == nil &&
			slices.ContainsFunc(spec.images(), func(image string) bool { return strings.HasPrefix(image, host+"/") })
	}) {
		writeError(w, http.StatusConflict, "blueprint_not_approved", "No approved blueprint of this account uses this registry")
		return
	}
	s.services.registries.Lock()
	defer s.services.registries.Unlock()
	owner, present, ok := s.registryOwner(w, r, dev.ID, host)
	if !ok {
		return
	}
	if present && owner != c.account.ID {
		writeError(w, http.StatusConflict, "registry_conflict", "This node has a login for this registry that somebody else saved")
		return
	}
	if _, ok := s.saveRegistry(w, r, dev, host, req.Username, req.Password); !ok {
		return
	}
	if err := s.store.SetServiceRegistry(r.Context(), store.ServiceRegistry{DeviceID: dev.ID, Host: host, Username: req.Username, AccountID: c.account.ID}); err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "The node has the login, but Orbit could not note whose it is")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleServiceDeleteRegistry(w http.ResponseWriter, r *http.Request) {
	dev, ok := s.serviceNode(w, r, r.PathValue("node"))
	if !ok {
		return
	}
	s.services.registries.Lock()
	defer s.services.registries.Unlock()
	host, _ := workloads.RegistryHost(r.PathValue("host"))
	owner, _, ok := s.registryOwner(w, r, dev.ID, host)
	if !ok {
		return
	}
	if owner != serviceFrom(r).account.ID {
		writeError(w, http.StatusNotFound, "not_found", "This account has no such login here")
		return
	}
	r.SetPathValue("id", dev.ID)
	s.handleDeleteRegistry(w, r)
}

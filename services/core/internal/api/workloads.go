package api

// Workloads: containers that a person runs on a device with Orbit. The control
// plane keeps what is wanted, the workload agent makes it so and reports what is
// really there. The management agent of the same device only opens the ports.

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/vctr/compute-hub/services/core/internal/audit"
	"github.com/vctr/compute-hub/services/core/internal/auth"
	"github.com/vctr/compute-hub/services/core/internal/hub"
	"github.com/vctr/compute-hub/services/core/internal/model"
	"github.com/vctr/compute-hub/services/core/internal/releases"
	"github.com/vctr/compute-hub/services/core/internal/store"
	"github.com/vctr/compute-hub/services/core/internal/workloads"
)

const workloadSetupTTL = 15 * time.Minute

// workloadState holds only what devices said since the last start. It is not
// saved: a state that nobody confirmed any more is "unknown", not the old one.
type workloadState struct {
	mu      sync.Mutex
	reports map[string]workloads.Report
	ports   map[string]devicePorts
	updated map[string]string        // device -> version it was asked to install
	ended   map[string]int64         // workload -> update whose end was taken over
	copies  map[string]*workloadCopy // the last one of each workload

	change  sync.Mutex // one change of the list at a time, so that ports stay unique
	portsMu sync.Mutex // one request to open ports at a time, so that the last one wins
}

type devicePorts struct {
	host   string
	home   []string
	err    string
	byPort map[workloads.Door]workloads.PortResult
}

func newWorkloadState() *workloadState {
	return &workloadState{reports: map[string]workloads.Report{}, ports: map[string]devicePorts{}, updated: map[string]string{}, ended: map[string]int64{},
		copies: map[string]*workloadCopy{}}
}

func (s *Server) registerWorkloadRoutes() {
	handle := func(pattern string, role model.Role, fn http.HandlerFunc) {
		s.mux.Handle(pattern, s.requireSession(role, fn))
	}
	handle("GET /api/v1/workload-templates", model.RoleViewer, s.handleWorkloadTemplates)
	handle("GET /api/v1/workload-templates/own", model.RoleAdmin, s.handleListOwnTemplates)
	handle("POST /api/v1/workload-templates/own", model.RoleAdmin, s.handleSaveOwnTemplate)
	handle("PUT /api/v1/workload-templates/own/{template}", model.RoleAdmin, s.handleSaveOwnTemplate)
	handle("DELETE /api/v1/workload-templates/own/{template}", model.RoleAdmin, s.handleDeleteOwnTemplate)
	handle("POST /api/v1/workload-placements", model.RoleAdmin, s.handlePlacement)
	handle("GET /api/v1/devices/{id}/workloads", model.RoleViewer, s.handleListWorkloads)
	handle("POST /api/v1/devices/{id}/workloads/setup", model.RoleAdmin, s.handleWorkloadSetup)
	handle("POST /api/v1/devices/{id}/workloads/revoke", model.RoleAdmin, s.handleWorkloadRevoke)
	handle("POST /api/v1/devices/{id}/workloads", model.RoleAdmin, s.handleInstallWorkload)
	handle("POST /api/v1/devices/{id}/workloads/image", model.RoleAdmin, s.handleWorkloadImage)
	handle("POST /api/v1/devices/{id}/workloads/own", model.RoleAdmin, s.handleInstallOwn)
	handle("GET /api/v1/devices/{id}/workloads/{workload}", model.RoleAdmin, s.handleGetWorkload)
	handle("PUT /api/v1/devices/{id}/workloads/{workload}", model.RoleAdmin, s.handleEditOwn)
	handle("PUT /api/v1/devices/{id}/workloads/{workload}/state", model.RoleOperator, s.handleWorkloadWanted)
	handle("GET /api/v1/devices/{id}/workloads/{workload}/logs", model.RoleOperator, s.handleWorkloadLogs)
	handle("DELETE /api/v1/devices/{id}/workloads/{workload}", model.RoleAdmin, s.handleRemoveWorkload)
	handle("GET /api/v1/devices/{id}/workloads/{workload}/backups", model.RoleOperator, s.handleListBackups)
	handle("PUT /api/v1/devices/{id}/workloads/{workload}/backups", model.RoleAdmin, s.handleBackupPlan)
	handle("POST /api/v1/devices/{id}/workloads/{workload}/backups", model.RoleOperator, s.backupAction("create", "workload.backup_made", "A backup stops the workload for a moment and"))
	handle("POST /api/v1/devices/{id}/workloads/{workload}/backups/{backup}/test", model.RoleOperator, s.backupAction("test", "workload.backup_tested", ""))
	handle("POST /api/v1/devices/{id}/workloads/{workload}/backups/{backup}/restore", model.RoleAdmin, s.backupAction("restore", "workload.restored", "Replacing the data with a backup"))
	handle("DELETE /api/v1/devices/{id}/workloads/{workload}/backups/{backup}", model.RoleAdmin, s.backupAction("delete", "workload.backup_deleted", "Deleting a backup"))

	handle("POST /api/v1/devices/{id}/workloads/{workload}/backups/{backup}/copy", model.RoleAdmin, s.handleCopyWorkload)
	handle("PUT /api/v1/devices/{id}/workloads/{workload}/reach", model.RoleAdmin, s.handleWorkloadReach)
	handle("GET /api/v1/devices/{id}/workloads/{workload}/update", model.RoleAdmin, s.handleFindUpdate)
	handle("POST /api/v1/devices/{id}/workloads/{workload}/update", model.RoleAdmin, s.handleUpdateWorkload)
	handle("GET /api/v1/devices/{id}/workloads/{workload}/usage", model.RoleViewer, s.handleWorkloadUsage)
	handle("GET /api/v1/devices/{id}/workload-registries", model.RoleAdmin, s.handleListRegistries)
	handle("POST /api/v1/devices/{id}/workload-registries", model.RoleAdmin, s.handleSaveRegistry)
	handle("DELETE /api/v1/devices/{id}/workload-registries/{host}", model.RoleAdmin, s.handleDeleteRegistry)
	handle("POST /api/v1/devices/{id}/kept-workloads/{workload}", model.RoleAdmin, s.handleBringBack)
	handle("DELETE /api/v1/devices/{id}/kept-workloads/{workload}", model.RoleAdmin, s.handleDeleteKept)

	// The setup command runs beside the management agent and needs its token too.
	s.mux.HandleFunc("POST /api/v1/agent/workloads/enroll", s.requireAgent(s.handleEnrollWorkloads))
	s.mux.HandleFunc("POST /api/v1/agent/workloads/removed", s.requireAgent(s.handleWorkloadsRemoved))
	s.mux.HandleFunc("GET /api/v1/agent/workloads/ws", s.handleWorkloadWS)
	s.mux.HandleFunc("PUT /api/v1/agent/workloads/copies/{transfer}", s.handleSendCopy)
	s.mux.HandleFunc("GET /api/v1/agent/workloads/copies/{transfer}", s.handleFetchCopy)
	s.mux.HandleFunc("POST /api/v1/agent/workloads/copies/{transfer}/result", s.handleCopyResult)
}

// ---------- what people see ----------

type workloadAccessView struct {
	Name    string `json:"name"`
	Port    int    `json:"port"`
	Address string `json:"address,omitempty"`
	Open    bool   `json:"open"`
	Web     bool   `json:"web"`
	// Protocol is tcp or udp.
	Protocol string `json:"protocol"`
	Message  string `json:"message,omitempty"`
	// Reach is tailnet, home or public. Beyond the tailnet, OpenOutside says whether
	// the device really opened it there, OutsideMessage why not.
	Reach          string   `json:"reach"`
	OpenOutside    bool     `json:"open_outside,omitempty"`
	OutsideMessage string   `json:"outside_message,omitempty"`
	HomeAddresses  []string `json:"home_addresses,omitempty"`
}

type workloadView struct {
	ID          string               `json:"id"`
	Name        string               `json:"name"`
	Template    string               `json:"template"`
	Wanted      string               `json:"wanted"`
	State       string               `json:"state"`
	Message     string               `json:"message,omitempty"`
	MemoryMB    int                  `json:"memory_mb"`
	MemoryBytes int64                `json:"memory_bytes,omitempty"`
	StartedAt   *time.Time           `json:"started_at,omitempty"`
	CreatedAt   time.Time            `json:"created_at"`
	Access      []workloadAccessView `json:"access"`
	Containers  []containerView      `json:"containers"`
	// HasData is false when no folder is kept: then there is nothing to back up.
	HasData       bool       `json:"has_data"`
	BackupHour    *int       `json:"backup_hour"`
	LastBackup    *time.Time `json:"last_backup,omitempty"`
	BackupProblem string     `json:"backup_problem,omitempty"`
	Testing       string     `json:"testing,omitempty"`
	Checking      bool       `json:"checking,omitempty"`
	// Updating is true until the device has decided about a newer version.
	Updating   bool                    `json:"updating,omitempty"`
	LastUpdate *workloads.UpdateResult `json:"last_update,omitempty"`
	Usage      []workloads.Usage       `json:"usage,omitempty"`
	DataBytes  *int64                  `json:"data_bytes,omitempty"`
	// Previous are earlier versions that one can go back to.
	Previous []store.PastVersion `json:"previous,omitempty"`
	// Copy is the last copy to another device since Orbit started.
	Copy *copyView `json:"copy,omitempty"`
	// Service is the name of the service account that owns it, if one does.
	Service string `json:"service,omitempty"`
}

// containerView leaves the settings out: not everybody who sees the workload
// may see them.
type containerView struct {
	Name     string `json:"name"`
	Image    string `json:"image"`
	MemoryMB int    `json:"memory_mb"`
	Root     bool   `json:"root,omitempty"`
	// Tag is the version that a person chose; Image has the digest that runs.
	Tag  string  `json:"tag,omitempty"`
	CPUs float64 `json:"cpus"`
	PIDs int     `json:"pids"`
	// Restart is always, on-failure or no.
	Restart string `json:"restart"`
}

type workloadAccountView struct {
	SetUp        bool   `json:"set_up"`
	Allowed      bool   `json:"allowed"`
	Online       bool   `json:"online"`
	AgentVersion string `json:"agent_version,omitempty"`
	Runtime      string `json:"runtime,omitempty"`
	MemoryMB     int    `json:"memory_mb,omitempty"`
	CPUs         int    `json:"cpus,omitempty"`
	Arch         string `json:"arch,omitempty"`
	DiskFreeMB   int64  `json:"disk_free_mb,omitempty"`
	OwnImages    bool   `json:"own_images"`
	// Reach is how far the owner lets ports open: tailnet, home or public.
	Reach   string `json:"reach"`
	Problem string `json:"problem,omitempty"`
	// Features are what both agents of the device can do; older ones lack some.
	Features []string `json:"features"`
}

func (s *Server) workloadAccount(ctx context.Context, dev model.Device) (workloadAccountView, error) {
	ready, err := s.store.WorkloadAccountReady(ctx, dev.ID)
	v := workloadAccountView{SetUp: ready, Allowed: dev.Capabilities.Workloads, Features: []string{}, Reach: reachName(dev.Capabilities.WorkloadReach)}
	s.workloads.mu.Lock()
	defer s.workloads.mu.Unlock()
	if rep, ok := s.workloads.reports[dev.ID]; ok && s.hub.IsAgentConnected(hub.WorkloadSlot(dev.ID)) {
		v.Online = true
		v.OwnImages = rep.OwnImages
		for _, f := range workloads.Features {
			// The management agent opens the ports, so UDP needs both.
			if slices.Contains(rep.Features, f) && (f != workloads.FeatureUDP || dev.Capabilities.WorkloadUDP) {
				v.Features = append(v.Features, f)
			}
		}
		v.AgentVersion, v.Runtime, v.MemoryMB, v.CPUs, v.Problem = rep.AgentVersion, rep.Runtime, rep.MemoryMB, rep.CPUs, rep.Problem
		v.Arch, v.DiskFreeMB = rep.Arch, rep.DiskFreeMB
	}
	return v, err
}

func reachName(reach string) string { return cmp.Or(reach, "tailnet") }

func (s *Server) viewWorkload(w store.WorkloadRow) workloadView {
	v := workloadView{ID: w.ID, Name: w.Name, Template: w.Template, Wanted: w.Wanted, State: "unknown",
		MemoryMB: w.MemoryMB(), CreatedAt: w.CreatedAt, Access: []workloadAccessView{}, HasData: w.HasData(), BackupHour: w.BackupHour,
		Updating: w.Update != nil, LastUpdate: w.LastUpdate, Service: w.ServiceName}
	// Before its update has worked, the old version is what runs.
	for _, c := range w.Before().Containers {
		v.Containers = append(v.Containers, containerView{Name: c.Name, Image: c.Image, MemoryMB: c.MemoryMB, Root: c.Root, Tag: c.Tag, CPUs: c.CPUs, PIDs: c.PIDs, Restart: cmp.Or(c.Restart, "always")})
	}
	for _, p := range w.Previous {
		if w.Update == nil && fitsAgain(w, p) {
			v.Previous = append(v.Previous, p)
		}
	}
	s.workloads.mu.Lock()
	defer s.workloads.mu.Unlock()
	if rep, ok := s.workloads.reports[w.DeviceID]; !ok || !s.hub.IsAgentConnected(hub.WorkloadSlot(w.DeviceID)) {
		v.Message = "The device does not report its containers right now"
	} else {
		v.State = "pending"
		for _, r := range rep.Workloads {
			if r.ID == w.ID && r.Revision == w.Revision {
				v.State, v.Message, v.MemoryBytes, v.StartedAt = r.State, r.Message, r.MemoryBytes, r.StartedAt
				v.Testing, v.Checking = r.Testing, r.Checking
			}
			if r.ID == w.ID { // true whatever was asked for since
				v.LastBackup, v.BackupProblem = r.LastBackup, r.BackupProblem
				v.Usage, v.DataBytes = r.Usage, r.DataBytes
			}
		}
	}
	if c := s.workloads.copies[w.ID]; c != nil {
		v.Copy = c.view()
	}
	ports := s.workloads.ports[w.DeviceID]
	for _, a := range w.Access {
		view := workloadAccessView{Name: a.Name, Port: a.Port, Web: a.Web, Address: ports.host, Message: ports.err, Protocol: protocolName(a.Protocol), Reach: reachName(a.Reach)}
		if res, known := ports.byPort[a.Door()]; known {
			view.Open, view.Message = res.Error == "", res.Error
			if a.Reach != "" {
				view.OutsideMessage = res.Outside
				if res.Reach != a.Reach && res.Outside == "" {
					view.OutsideMessage = "The device has not confirmed this"
				}
				view.OpenOutside = view.OutsideMessage == ""
				if view.OpenOutside && !(a.Web && a.Reach == workloads.ReachPublic) {
					view.HomeAddresses = ports.home
				}
			} else if res.Reach != "" && res.Outside == "" {
				view.OutsideMessage = "The device has not confirmed that this is closed. Until it does, it may still be open outside the tailnet."
			}
		}
		v.Access = append(v.Access, view)
	}
	return v
}

func (s *Server) workloadsChanged(deviceID string) {
	s.hub.Broadcast("workloads.updated", map[string]string{"device_id": deviceID})
}

func (s *Server) handleWorkloadTemplates(w http.ResponseWriter, _ *http.Request) {
	type view struct {
		ID          string             `json:"id"`
		Name        string             `json:"name"`
		Description string             `json:"description"`
		License     *workloads.License `json:"license,omitempty"`
		Options     []workloads.Option `json:"options"`
	}
	out := []view{}
	for _, t := range workloads.Templates {
		out = append(out, view{t.ID, t.Name, t.Description, t.License, t.Options})
	}
	writeJSON(w, http.StatusOK, map[string]any{"templates": out})
}

// workloadDevice loads the device of the request or answers for the caller.
func (s *Server) workloadDevice(w http.ResponseWriter, r *http.Request) (model.Device, bool) {
	dev, err := s.store.GetDevice(r.Context(), r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusNotFound, "not_found", "Device not found")
		return model.Device{}, false
	}
	return dev, true
}

// workload loads the workload of the request or answers for the caller.
func (s *Server) workload(w http.ResponseWriter, r *http.Request) (store.WorkloadRow, bool) {
	list, err := s.store.ListWorkloads(r.Context(), r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to load the workloads")
		return store.WorkloadRow{}, false
	}
	i := slices.IndexFunc(list, func(row store.WorkloadRow) bool { return row.ID == r.PathValue("workload") })
	if i < 0 {
		writeError(w, http.StatusNotFound, "not_found", "Workload not found")
		return store.WorkloadRow{}, false
	}
	return list[i], serviceMayChange(w, r, list[i])
}

func (s *Server) handleListWorkloads(w http.ResponseWriter, r *http.Request) {
	dev, ok := s.workloadDevice(w, r)
	if !ok {
		return
	}
	account, err := s.workloadAccount(r.Context(), dev)
	list, listErr := s.store.ListWorkloads(r.Context(), dev.ID)
	if err != nil || listErr != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to load the workloads")
		return
	}
	views := []workloadView{}
	for _, row := range list {
		views = append(views, s.viewWorkload(row))
	}
	keptList, err := s.store.ListKeptWorkloads(r.Context(), dev.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to load the workloads")
		return
	}
	kept := []keptView{}
	for _, row := range keptList {
		kept = append(kept, keptView{ID: row.ID, Name: row.Name, Template: row.Template, KeptAt: row.KeptAt, MemoryMB: row.MemoryMB()})
	}
	writeJSON(w, http.StatusOK, map[string]any{"account": account, "workloads": views, "kept": kept})
}

// ---------- the account ----------

func (s *Server) handleWorkloadSetup(w http.ResponseWriter, r *http.Request) {
	dev, ok := s.workloadDevice(w, r)
	if !ok {
		return
	}
	if dev.OS != "linux" {
		writeError(w, http.StatusBadRequest, "unsupported", "Workloads run on Linux devices only for now")
		return
	}
	token, expires, err := s.store.CreateWorkloadSetup(r.Context(), dev.ID, workloadSetupTTL)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to create the setup token")
		return
	}
	s.auditSecurity(r, dev.ID, "workloads.setup_started", "workload_account", dev.ID, nil)
	writeJSON(w, http.StatusCreated, map[string]any{"token": token, "expires_at": expires,
		"command": "compute-hub-agent workloads setup --token " + token})
}

func (s *Server) handleEnrollWorkloads(w http.ResponseWriter, r *http.Request) {
	dev := agentFromCtx(r)
	var req struct {
		Token string `json:"token"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_body", "Invalid JSON payload")
		return
	}
	entry := audit.Entry{ActorType: "agent", ActorEmail: dev.Name, DeviceID: &dev.ID, Action: "workloads.enrolled",
		ResourceType: "workload_account", ResourceID: dev.ID, Outcome: "success", IPAddress: audit.ClientIP(r), UserAgent: r.UserAgent()}
	token, err := s.store.EnrollWorkloads(r.Context(), dev.ID, strings.TrimSpace(req.Token))
	if errors.Is(err, store.ErrInvalidToken) {
		entry.Action, entry.Outcome = "workloads.enroll_failed", "denied"
		s.audit.Record(r.Context(), entry)
		writeError(w, http.StatusUnauthorized, "invalid_token", "The setup token is wrong, used, expired or for another device. Create a new one in Orbit.")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to set up the workload account")
		return
	}
	s.hub.RevokeAndDisconnect(hub.WorkloadSlot(dev.ID)) // the old token is void
	s.audit.Record(r.Context(), entry)
	s.workloadsChanged(dev.ID)
	writeJSON(w, http.StatusCreated, map[string]any{"agent_token": token, "device_id": dev.ID, "device_name": dev.Name})
}

func (s *Server) revokeWorkloads(ctx context.Context, deviceID string) error {
	if err := s.store.RevokeWorkloadAccount(ctx, deviceID); err != nil {
		return err
	}
	s.hub.RevokeAndDisconnect(hub.WorkloadSlot(deviceID))
	s.workloadsChanged(deviceID)
	return nil
}

// handleWorkloadRevoke takes the account's access to Orbit away. Its containers
// keep running until somebody removes the account on the device.
func (s *Server) handleWorkloadRevoke(w http.ResponseWriter, r *http.Request) {
	dev, ok := s.workloadDevice(w, r)
	if !ok || !confirmed(w, r, "Taking the workload account's access away") {
		return
	}
	if err := s.revokeWorkloads(r.Context(), dev.ID); err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to revoke the workload account")
		return
	}
	s.auditSecurity(r, dev.ID, "workloads.revoked", "workload_account", dev.ID, nil)
	w.WriteHeader(http.StatusNoContent)
}

// handleWorkloadsRemoved is called after the account was deleted on the device.
func (s *Server) handleWorkloadsRemoved(w http.ResponseWriter, r *http.Request) {
	dev := agentFromCtx(r)
	s.workloads.change.Lock()
	err := errors.Join(s.revokeWorkloads(r.Context(), dev.ID), s.store.ForgetWorkloads(r.Context(), dev.ID))
	s.workloads.change.Unlock()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to forget the workload account")
		return
	}
	s.audit.Record(r.Context(), audit.Entry{ActorType: "agent", ActorEmail: dev.Name, DeviceID: &dev.ID, Action: "workloads.account_removed",
		ResourceType: "workload_account", ResourceID: dev.ID, Outcome: "success", IPAddress: audit.ClientIP(r), UserAgent: r.UserAgent()})
	s.workloadsChanged(dev.ID)
	w.WriteHeader(http.StatusNoContent)
}

func confirmed(w http.ResponseWriter, r *http.Request, what string) bool {
	var req struct {
		Confirm bool `json:"confirm"`
	}
	// The Service API has no body in DELETE, because not everything passes one on.
	if serviceFrom(r) != nil && r.Method == http.MethodDelete {
		req.Confirm = r.URL.Query().Get("confirm") == "true"
	} else if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_body", "Invalid JSON payload")
		return false
	}
	if !req.Confirm {
		writeError(w, http.StatusBadRequest, "confirmation_required", what+" requires confirm=true")
	}
	return req.Confirm
}

// ---------- changes ----------

func gigabytes(mb int) string { return strconv.FormatFloat(float64(mb)/1024, 'f', 1, 64) + " GB" }

// room answers why no more memory can be given out, or nothing. The account's
// limit on the device holds in any case; this only says so early and clearly.
func room(account workloadAccountView, list []store.WorkloadRow, needMB int) string {
	for _, row := range list {
		if row.Wanted == workloads.Running {
			needMB += row.MemoryMB()
		}
	}
	if needMB > account.MemoryMB {
		return "The running workloads would need " + gigabytes(needMB) + ", but this device gives them " + gigabytes(account.MemoryMB) + " in total. Stop one or choose less memory."
	}
	return ""
}

func (s *Server) handleInstallWorkload(w http.ResponseWriter, r *http.Request) {
	dev, ok := s.workloadDevice(w, r)
	if !ok {
		return
	}
	var req struct {
		Template      string            `json:"template"`
		Name          string            `json:"name"`
		Options       map[string]string `json:"options"`
		AcceptLicense bool              `json:"accept_license"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_body", "Invalid JSON payload")
		return
	}
	tpl, found := workloads.FindTemplate(req.Template)
	if !found {
		writeError(w, http.StatusBadRequest, "unknown_template", "This template does not exist")
		return
	}
	if tpl.License != nil && !req.AcceptLicense {
		writeError(w, http.StatusBadRequest, "license_required", "You have to accept the "+tpl.License.Name+" first: "+tpl.License.URL)
		return
	}
	details := map[string]any{"template": tpl.ID}
	if tpl.License != nil {
		details["accepted_license"] = tpl.License.Name
	}
	if strings.TrimSpace(req.Name) == "" {
		req.Name = tpl.Name
	}
	s.install(w, r, dev, installation{name: req.Name, template: tpl.ID, details: details,
		build: func(hosts map[int]bool, ports map[workloads.Door]bool) ([]workloads.Container, []workloads.Access, error) {
			return tpl.Build(req.Options, hosts, ports)
		}})
}

// readyAccount answers for the caller when nothing can be installed.
func (s *Server) readyAccount(w http.ResponseWriter, r *http.Request, dev model.Device, own bool, features ...string) (workloadAccountView, bool) {
	account, err := s.workloadAccount(r.Context(), dev)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to load the workload account")
		return account, false
	}
	if code, why := account.blocked(own, features...); code != "" {
		writeError(w, http.StatusConflict, code, why)
		return account, false
	}
	return account, true
}

// blocked says why nothing can be installed; an empty code means that it can.
func (a workloadAccountView) blocked(own bool, features ...string) (code, why string) {
	switch {
	case !a.SetUp:
		return "not_set_up", "This device is not set up for workloads yet"
	case !a.Allowed:
		return "not_allowed", "Workloads are turned off on this device. Allow them there with: compute-hub-agent configure --allow-workloads, then restart the agent"
	case !a.Online:
		return "device_offline", "The workload agent of this device is offline"
	case a.Problem != "":
		return "not_ready", a.Problem
	case own && !a.OwnImages:
		return "own_images_off", "This device only runs the applications that come with Orbit. Allow others there with: compute-hub-agent workloads setup --allow-own-images"
	case slices.ContainsFunc(features, func(f string) bool { return !slices.Contains(a.Features, f) }):
		return "agent_too_old", "The agents of this device are too old for this. Update them first."
	}
	return "", ""
}

// featuresFor are what a device needs for this workload.
func featuresFor(w workloads.Workload) (out []string) {
	if w.HasUDP() {
		out = append(out, workloads.FeatureUDP)
	}
	if w.Managed() {
		out = append(out, workloads.FeatureLifecycle)
	}
	return out
}

// usedPorts are the loopback ports and the ways in that workloads have.
func usedPorts(list []store.WorkloadRow) (hosts map[int]bool, doors map[workloads.Door]bool) {
	hosts, doors = map[int]bool{}, map[workloads.Door]bool{}
	for _, row := range list {
		for _, c := range row.Containers {
			for _, p := range c.Ports {
				hosts[p.Host] = true
			}
		}
		for _, a := range row.Access {
			doors[a.Door()] = true
		}
	}
	return hosts, doors
}

// installation is a new workload, from a template or put together by a person,
// or new settings for one.
type installation struct {
	change         string // id of the workload to change
	name, template string
	secrets        map[string]string
	details        map[string]any // for the audit log
	// Of a service: where the settings come from, its name for a new workload, and
	// the hour of the backup if it chose one.
	blueprint, reference string
	backupHour           **int
	build                func(usedHosts map[int]bool, usedPorts map[workloads.Door]bool) ([]workloads.Container, []workloads.Access, error)
}

func (s *Server) install(w http.ResponseWriter, r *http.Request, dev model.Device, in installation) {
	account, ok := s.readyAccount(w, r, dev, in.template == "")
	if !ok {
		return
	}
	s.workloads.change.Lock()
	defer s.workloads.change.Unlock()
	list, err := s.store.ListWorkloads(r.Context(), dev.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to load the workloads")
		return
	}
	hour := defaultBackupHour
	row := store.WorkloadRow{
		Workload: workloads.Workload{ID: auth.GenerateID("wl"), Revision: 1, Wanted: workloads.Running, BackupHour: &hour},
		DeviceID: dev.ID, Template: in.template, CreatedBy: actorName(r), CreatedAt: time.Now().UTC(),
		Reference: in.reference,
	}
	if in.backupHour != nil {
		row.BackupHour = *in.backupHour
	}
	caller := serviceFrom(r)
	if caller != nil {
		row.ServiceAccountID, row.ServiceName = caller.account.ID, caller.account.Name
	}
	if in.reference != "" && s.sameReference(w, r, in.reference, in.blueprint) {
		return
	}
	if in.change != "" {
		i := slices.IndexFunc(list, func(o store.WorkloadRow) bool { return o.ID == in.change })
		if i < 0 || list[i].Wanted == workloads.Removed {
			writeError(w, http.StatusConflict, "being_removed", "This workload is being removed")
			return
		}
		row = list[i]
		if !serviceMayChange(w, r, row) {
			return
		}
		if row.Update != nil {
			writeError(w, http.StatusConflict, "being_updated", "An update of this workload is not finished yet")
			return
		}
		list = slices.Delete(list, i, i+1)
		row.Revision++
		row.Edited = row.Revision
	}
	hosts, ports := usedPorts(list)
	containers, access, err := in.build(hosts, ports)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_options", err.Error())
		return
	}
	before := row
	row.Name, row.Containers, row.Access = strings.TrimSpace(in.name), containers, access
	row.BlueprintID = in.blueprint
	if in.change != "" {
		// An administrator opened a port for this program. A service that puts
		// another one behind it has to ask again.
		if caller == nil || samePrograms(before.Containers, containers) {
			row.Access = keepReach(before, row)
		}
		row.Remember(before.Containers, time.Now())
	}
	if err := row.Validate(); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_workload", err.Error())
		return
	}
	if _, ok := s.readyAccount(w, r, dev, in.template == "", featuresFor(row.Workload)...); !ok {
		return
	}
	if caller != nil && (!s.stillApproved(w, r, row) || !s.withinQuota(w, r, row, in.change == "")) {
		return
	}
	if msg := room(account, list, row.MemoryMB()); msg != "" && row.Wanted == workloads.Running {
		writeError(w, http.StatusConflict, "no_room", msg)
		return
	}
	if !s.sendSecrets(w, r, row, in.secrets) {
		return
	}
	save, action := s.store.CreateWorkload, "workload.installed"
	if in.change != "" {
		save, action = s.store.ChangeWorkload, "workload.changed"
	}
	if err := save(r.Context(), row); err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to save the workload")
		return
	}
	in.details["name"], in.details["memory_mb"] = row.Name, row.MemoryMB()
	s.auditSecurity(r, dev.ID, action, "workload", row.ID, in.details)
	s.pushWorkloads(r.Context(), dev.ID)
	s.answerWorkload(w, r, http.StatusAccepted, row)
}

func samePrograms(before, after []workloads.Container) bool {
	return slices.EqualFunc(before, after, func(a, b workloads.Container) bool { return a.Name == b.Name && repo(a.Image) == repo(b.Image) })
}

// sendSecrets passes the values straight to the device. Orbit keeps no copy of them.
func (s *Server) sendSecrets(w http.ResponseWriter, r *http.Request, row store.WorkloadRow, secrets map[string]string) bool {
	if len(secrets) == 0 {
		return true
	}
	var res struct {
		Error string `json:"error"`
	}
	raw, err := s.hub.Request(r.Context(), hub.WorkloadSlot(row.DeviceID), auth.GenerateID("inf"), "workload_secrets",
		map[string]any{"id": row.ID, "secrets": secrets}, 30*time.Second)
	if err != nil || json.Unmarshal(raw, &res) != nil || res.Error != "" {
		writeError(w, http.StatusBadGateway, "secrets_failed", "The device could not store the secrets. Nothing was changed. "+res.Error)
		return false
	}
	return true
}

// answerWorkload describes a workload to whoever asked, in the form of their API.
func (s *Server) answerWorkload(w http.ResponseWriter, r *http.Request, status int, row store.WorkloadRow) {
	if serviceFrom(r) != nil {
		writeJSON(w, status, map[string]any{"workload": s.serviceWorkloadView(row)})
		return
	}
	writeJSON(w, status, map[string]any{"workload": s.viewWorkload(row)})
}

func (s *Server) handleWorkloadWanted(w http.ResponseWriter, r *http.Request) {
	dev, ok := s.workloadDevice(w, r)
	if !ok {
		return
	}
	var req struct {
		Wanted  string `json:"wanted"`
		Confirm bool   `json:"confirm"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_body", "Invalid JSON payload")
		return
	}
	if req.Wanted != workloads.Running && req.Wanted != workloads.Stopped {
		writeError(w, http.StatusBadRequest, "invalid_state", "Choose running or stopped")
		return
	}
	if req.Wanted == workloads.Stopped && !req.Confirm {
		writeError(w, http.StatusBadRequest, "confirmation_required", "Stopping a workload requires confirm=true")
		return
	}
	s.changeWanted(w, r, dev, req.Wanted)
}

// changeWanted starts or stops it.
func (s *Server) changeWanted(w http.ResponseWriter, r *http.Request, dev model.Device, wanted string) {
	s.workloads.change.Lock()
	defer s.workloads.change.Unlock()
	row, ok := s.workload(w, r)
	if !ok {
		return
	}
	account, err := s.workloadAccount(r.Context(), dev)
	list, listErr := s.store.ListWorkloads(r.Context(), dev.ID)
	if err != nil || listErr != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to load the workloads")
		return
	}
	if wanted == workloads.Running {
		if serviceFrom(r) != nil && (!s.stillApproved(w, r, row) || !s.withinQuota(w, r, row, true)) {
			return
		}
		if !account.Allowed {
			writeError(w, http.StatusConflict, "not_allowed", "Workloads are turned off on this device")
			return
		}
		others := slices.DeleteFunc(list, func(o store.WorkloadRow) bool { return o.ID == row.ID })
		if msg := room(account, others, row.MemoryMB()); account.Online && msg != "" {
			writeError(w, http.StatusConflict, "no_room", msg)
			return
		}
	}
	s.setWanted(w, r, row, wanted, false)
}

func (s *Server) handleRemoveWorkload(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Confirm    bool `json:"confirm"`
		DeleteData bool `json:"delete_data"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_body", "Invalid JSON payload")
		return
	}
	if !req.Confirm {
		writeError(w, http.StatusBadRequest, "confirmation_required", "Removing a workload requires confirm=true")
		return
	}
	s.remove(w, r, req.DeleteData)
}

func (s *Server) remove(w http.ResponseWriter, r *http.Request, deleteData bool) {
	s.workloads.change.Lock()
	defer s.workloads.change.Unlock()
	if row, ok := s.workload(w, r); ok {
		s.setWanted(w, r, row, workloads.Removed, deleteData)
	}
}

// setWanted saves the change and passes it on. Without a connection the device
// gets it as soon as it is back.
func (s *Server) setWanted(w http.ResponseWriter, r *http.Request, row store.WorkloadRow, wanted string, deleteData bool) {
	err := s.store.SetWorkloadWanted(r.Context(), row.DeviceID, row.ID, wanted, deleteData)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusConflict, "being_removed", "This workload is being removed")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to save the change")
		return
	}
	action := map[string]string{workloads.Running: "workload.started", workloads.Stopped: "workload.stopped", workloads.Removed: "workload.removed"}[wanted]
	s.auditSecurity(r, row.DeviceID, action, "workload", row.ID, map[string]any{"name": row.Name, "delete_data": deleteData})
	s.pushWorkloads(r.Context(), row.DeviceID)
	row.Wanted, row.Revision = wanted, row.Revision+1
	s.answerWorkload(w, r, http.StatusAccepted, row)
}

func (s *Server) handleWorkloadLogs(w http.ResponseWriter, r *http.Request) {
	row, ok := s.workload(w, r)
	if !ok {
		return
	}
	container := r.URL.Query().Get("container")
	if container == "" {
		container = row.Containers[0].Name
	}
	if !slices.ContainsFunc(row.Containers, func(c workloads.Container) bool { return c.Name == container }) {
		writeError(w, http.StatusNotFound, "not_found", "This workload has no such container")
		return
	}
	// With a cursor the device waits a moment for new lines.
	after := r.URL.Query().Get("after")
	if len(after) > 1000 {
		writeError(w, http.StatusBadRequest, "invalid_cursor", "This is not a cursor of a log")
		return
	}
	raw, err := s.hub.Request(r.Context(), hub.WorkloadSlot(row.DeviceID), auth.GenerateID("inf"), "workload_logs",
		map[string]string{"id": row.ID, "container": container, "after": after}, 30*time.Second)
	if errors.Is(err, hub.ErrAgentOffline) {
		writeError(w, http.StatusConflict, "device_offline", "The workload agent of this device is offline")
		return
	}
	if err != nil {
		writeError(w, http.StatusGatewayTimeout, "no_answer", "The device did not answer")
		return
	}
	var res struct {
		Lines  []string `json:"lines"`
		Cursor string   `json:"cursor"`
		Error  string   `json:"error"`
	}
	if json.Unmarshal(raw, &res) != nil || res.Error != "" {
		writeError(w, http.StatusBadGateway, "no_logs", "The device could not read the log: "+res.Error)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"lines": append([]string{}, res.Lines...), "cursor": res.Cursor})
}

// ---------- talking to the device ----------

// pushWorkloads sends the whole list to the workload agent and opens the ports
// that belong to it. Sending the same list twice changes nothing.
func (s *Server) pushWorkloads(ctx context.Context, deviceID string) {
	ctx = context.WithoutCancel(ctx)
	list, err := s.store.ListWorkloads(ctx, deviceID)
	if err != nil {
		s.logger.Error("workloads could not be loaded", "device_id", deviceID, "error", err)
		return
	}
	wanted := []workloads.Workload{}
	for _, row := range list {
		wanted = append(wanted, row.Workload)
	}
	if err := s.hub.SendToAgent(ctx, hub.WorkloadSlot(deviceID), map[string]any{
		"type": "workloads", "timestamp": time.Now().UTC(), "payload": map[string]any{"workloads": wanted},
	}); err != nil && !errors.Is(err, hub.ErrAgentOffline) {
		s.logger.Warn("workloads could not be sent", "device_id", deviceID, "error", err)
	}
	s.workloadsChanged(deviceID)
	go s.openWorkloadPorts(ctx, deviceID)
}

// openWorkloadPorts tells the management agent which ports the tailnet may
// reach. It closes every port that it opened before and that is not in the list.
func (s *Server) openWorkloadPorts(ctx context.Context, deviceID string) {
	s.workloads.portsMu.Lock()
	defer s.workloads.portsMu.Unlock()
	dev, err := s.store.GetDevice(ctx, deviceID)
	if err != nil || !s.hub.IsAgentConnected(deviceID) {
		return
	}
	ready, err := s.store.WorkloadAccountReady(ctx, deviceID)
	if err != nil || !ready && !dev.Capabilities.Workloads {
		return // nothing to do with workloads
	}
	list, err := s.store.ListWorkloads(ctx, deviceID)
	if err != nil {
		return
	}
	if !dev.Capabilities.Workloads {
		list = nil // the owner turned them off: close everything
	}
	ways := []workloads.Access{}
	state := devicePorts{byPort: map[workloads.Door]workloads.PortResult{}}
	for _, row := range list {
		if row.Wanted != workloads.Running {
			continue
		}
		for _, a := range row.Access {
			if a.Protocol == workloads.UDP && !dev.Capabilities.WorkloadUDP {
				// An older agent would open it for TCP.
				state.byPort[a.Door()] = workloads.PortResult{Error: "The agent of this device is too old for UDP. Update it first."}
				continue
			}
			ways = append(ways, a)
		}
	}
	raw, err := s.hub.Request(ctx, deviceID, auth.GenerateID("inf"), "workload_ports", map[string]any{"ports": ways}, 30*time.Second)
	var res workloads.OpenPorts
	switch {
	case err != nil:
		state.err = "The device did not confirm that the port is open"
	case json.Unmarshal(raw, &res) != nil:
		state.err = "The device gave no valid answer about the port"
	default:
		state.host, state.home, state.err = res.Host, res.Home, res.Error
		for _, p := range res.Ports {
			state.byPort[p.Door()] = p
		}
	}
	s.workloads.mu.Lock()
	if state.err != "" {
		// Nothing was heard about them, so what was open beyond the tailnet may still be.
		for door, p := range s.workloads.ports[deviceID].byPort {
			if _, known := state.byPort[door]; !known && p.Reach != "" && p.Outside == "" {
				p.Error = state.err
				state.byPort[door] = p
			}
		}
	}
	s.workloads.ports[deviceID] = state
	s.workloads.mu.Unlock()
	s.workloadsChanged(deviceID)
}

// workloadAgent is the device whose workload account sent the request.
func (s *Server) workloadAgent(r *http.Request) (model.Device, bool) {
	token, found := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if token = strings.TrimSpace(token); !found || token == "" {
		return model.Device{}, false
	}
	dev, err := s.store.GetDeviceByWorkloadTokenHash(r.Context(), auth.HashToken(token))
	return dev, err == nil
}

// handleWorkloadWS is the connection of the second identity. It understands the
// messages below and nothing else: it cannot report for the device, answer for
// the management agent, or be asked for a terminal, files, power or tunnels.
func (s *Server) handleWorkloadWS(w http.ResponseWriter, r *http.Request) {
	dev, ok := s.workloadAgent(r)
	if !ok {
		s.audit.Record(r.Context(), audit.Entry{ActorType: "agent", Action: "workloads.auth_failed", ResourceType: "agent_ws",
			Outcome: "denied", IPAddress: audit.ClientIP(r), UserAgent: r.UserAgent()})
		writeError(w, http.StatusUnauthorized, "invalid_agent_token", "Invalid or revoked workload token")
		return
	}
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true}) // no browser, bearer token
	if err != nil {
		return
	}
	conn.SetReadLimit(1 << 20)
	slot := hub.WorkloadSlot(dev.ID)
	ac := s.hub.RegisterAgent(slot, conn)
	record := func(action string) {
		s.audit.Record(context.WithoutCancel(r.Context()), audit.Entry{ActorType: "agent", ActorEmail: dev.Name, DeviceID: &dev.ID, Action: action,
			ResourceType: "workload_account", ResourceID: dev.ID, Outcome: "success", IPAddress: audit.ClientIP(r)})
	}
	record("workloads.connected")
	defer func() {
		_ = conn.Close(websocket.StatusNormalClosure, "closing")
		if s.hub.UnregisterAgent(ac) {
			s.workloads.mu.Lock()
			delete(s.workloads.reports, dev.ID)
			s.workloads.mu.Unlock()
			record("workloads.disconnected")
			s.workloadsChanged(dev.ID)
		}
	}()
	s.workloads.change.Lock() // the list sent last has to be the newest
	s.pushWorkloads(r.Context(), dev.ID)
	s.workloads.change.Unlock()

	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	go hub.Keepalive(ctx, conn, cancel)
	for {
		_, data, err := conn.Read(ctx)
		if err != nil {
			return
		}
		var env model.AgentEnvelope
		if json.Unmarshal(data, &env) != nil {
			continue
		}
		switch env.Type {
		case "workloads_state":
			var rep workloads.Report
			if json.Unmarshal(env.Payload, &rep) == nil {
				s.recordWorkloads(ctx, dev.ID, rep)
			}
		case "info_response":
			s.hub.ResolveInfo(slot, env.ID, env.Payload)
		}
	}
}

func (s *Server) recordWorkloads(ctx context.Context, deviceID string, rep workloads.Report) {
	for i := range rep.Workloads {
		w := &rep.Workloads[i]
		if !slices.Contains(workloads.States, w.State) {
			w.State = "unknown"
		}
		if w.State == workloads.Removed {
			if _, err := s.store.FinishWorkloadRemoval(ctx, deviceID, w.ID, w.Revision); err != nil {
				s.logger.Error("removed workload could not be deleted", "workload", w.ID, "error", err)
			}
		}
		s.recordUsage(ctx, deviceID, *w)
	}
	s.workloads.mu.Lock()
	s.workloads.reports[deviceID] = rep
	for _, w := range rep.Workloads {
		if w.Update != nil && s.workloads.ended[w.ID] != w.Update.Revision {
			// Not here: a change that waits for this device's answer holds the lock.
			go s.finishUpdate(context.WithoutCancel(ctx), deviceID, w.ID, *w.Update)
		}
	}
	s.workloads.mu.Unlock()
	s.workloadsChanged(deviceID)
	s.updateWorkloadAgent(ctx, deviceID, rep.AgentVersion)
}

// updateWorkloadAgent keeps both agents of a device on the same version: when the
// management agent was updated, the workload agent follows with the same signed
// release. It is asked once for each version, so a failed update is not repeated.
func (s *Server) updateWorkloadAgent(ctx context.Context, deviceID, version string) {
	dev, err := s.store.GetDevice(ctx, deviceID)
	if err != nil || !releases.Newer(dev.AgentVersion, version) {
		return
	}
	rel, ok := releases.Load(s.cfg.ReleaseDir)
	if !ok || rel.Version != dev.AgentVersion {
		return
	}
	s.workloads.mu.Lock()
	asked := s.workloads.updated[deviceID] == rel.Version
	s.workloads.updated[deviceID] = rel.Version
	s.workloads.mu.Unlock()
	if !asked {
		_ = s.hub.SendToAgent(ctx, hub.WorkloadSlot(deviceID), map[string]any{"type": "update", "timestamp": time.Now().UTC()})
	}
}

package api

// An application on another device. Its backup goes from one workload account to
// the other through core, which keeps nothing of it. The original stays as it is.

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/vctr/compute-hub/services/core/internal/audit"
	"github.com/vctr/compute-hub/services/core/internal/auth"
	"github.com/vctr/compute-hub/services/core/internal/hub"
	"github.com/vctr/compute-hub/services/core/internal/model"
	"github.com/vctr/compute-hub/services/core/internal/store"
	"github.com/vctr/compute-hub/services/core/internal/workloads"
)

// copyPatience is how long nothing may move. Reading a large copy back on the
// other device takes a while, too.
const copyPatience = 30 * time.Minute

// workloadCopy is one copy on its way. It is not saved: after a restart of core
// both devices notice that the connection ended and clean up.
type workloadCopy struct {
	transfer         string
	row              store.WorkloadRow // what the other device will get
	source, from, to string
	toName           string
	total            int64
	moved            atomic.Int64
	reader           *io.PipeReader
	writer           *io.PipeWriter

	mu                sync.Mutex
	sending, fetching bool
	ended             bool
	problem           string
	at                time.Time
}

type copyView struct {
	DeviceID   string `json:"device_id"`
	DeviceName string `json:"device_name"`
	// WorkloadID is the application on the other device, once it is there.
	WorkloadID string     `json:"workload_id,omitempty"`
	Bytes      int64      `json:"bytes"`
	TotalBytes int64      `json:"total_bytes"`
	Done       bool       `json:"done"`
	Error      string     `json:"error,omitempty"`
	EndedAt    *time.Time `json:"ended_at,omitempty"`
}

func (c *workloadCopy) view() *copyView {
	c.mu.Lock()
	defer c.mu.Unlock()
	v := &copyView{DeviceID: c.to, DeviceName: c.toName, Bytes: min(c.moved.Load(), c.total), TotalBytes: c.total, Done: c.ended, Error: c.problem}
	if c.ended {
		v.EndedAt = &c.at
		if c.problem == "" {
			v.WorkloadID, v.Bytes = c.row.ID, c.total
		}
	}
	return v
}

func (c *workloadCopy) running() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return !c.ended
}

// handleCopyWorkload needs the permission to manage both devices.
func (s *Server) handleCopyWorkload(w http.ResponseWriter, r *http.Request) {
	from, ok := s.workloadDevice(w, r)
	if !ok {
		return
	}
	var req struct {
		DeviceID string `json:"device_id"`
		Name     string `json:"name"`
		Password string `json:"password"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_body", "Invalid JSON payload")
		return
	}
	if !s.confirmPassword(w, r, req.Password) || !s.allowed(w, r, userFromCtx(r), req.DeviceID, model.PermManage) {
		return
	}
	to, err := s.store.GetDevice(r.Context(), req.DeviceID)
	if err != nil {
		writeError(w, http.StatusNotFound, "not_found", "The other device was not found")
		return
	}
	if to.ID == from.ID {
		writeError(w, http.StatusBadRequest, "same_device", "Choose another device")
		return
	}
	source, ok := s.workload(w, r)
	if !ok {
		return
	}
	if source.Update != nil || source.Wanted == workloads.Removed {
		writeError(w, http.StatusConflict, "busy", "Wait until the change of this workload is finished")
		return
	}
	if _, ok := s.readyAccount(w, r, from, false, workloads.FeatureCopies); !ok {
		return
	}
	var kept struct {
		Backups []workloads.Backup `json:"backups"`
	}
	if !s.askBackup(w, r, source, "workload_backups", map[string]string{}, &kept) {
		return
	}
	i := slices.IndexFunc(kept.Backups, func(b workloads.Backup) bool { return b.ID == r.PathValue("backup") })
	if i < 0 {
		writeError(w, http.StatusNotFound, "not_found", "Backup not found")
		return
	}
	backup := kept.Backups[i]

	need := demandOf(source.Workload, source.Template != "")
	v := placementView{}
	need.features = append(need.features, workloads.FeatureCopies)
	if s.judge(r.Context(), to, need, &v); !v.Fits {
		writeError(w, http.StatusConflict, "does_not_fit", to.Name+": "+v.Reason)
		return
	}

	c := &workloadCopy{transfer: "cp_" + strings.ToLower(rand.Text()), source: source.ID, from: from.ID, to: to.ID, toName: to.Name, total: backup.Bytes}
	c.reader, c.writer = io.Pipe()
	c.row = source
	c.row.ID, c.row.DeviceID, c.row.Revision, c.row.Edited, c.row.Wanted = auth.GenerateID("wl"), to.ID, 1, 0, workloads.Running
	c.row.LastUpdate, c.row.Previous = nil, nil
	// Whoever copies it owns the copy.
	c.row.ServiceAccountID, c.row.ServiceName, c.row.Reference, c.row.BlueprintID = "", "", "", ""
	c.row.CreatedBy, c.row.CreatedAt = userFromCtx(r).Email, time.Now().UTC()
	if name := strings.TrimSpace(req.Name); name != "" {
		c.row.Name = name
	}
	if err := c.row.Validate(); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_workload", err.Error())
		return
	}
	if !s.addCopy(c) {
		writeError(w, http.StatusConflict, "busy", "This workload is being copied already")
		return
	}
	var size int64
	s.workloads.mu.Lock()
	for _, e := range s.workloads.reports[from.ID].Workloads {
		if e.ID == source.ID && e.DataBytes != nil {
			size = *e.DataBytes
		}
	}
	s.workloads.mu.Unlock()
	if problem := s.startCopy(r.Context(), c, backup, size); problem != "" {
		s.endCopy(r.Context(), c, problem)
		writeError(w, http.StatusConflict, "copy_refused", problem)
		return
	}
	s.auditSecurity(r, from.ID, "workload.copy_started", "workload", source.ID, map[string]any{"name": source.Name, "to": to.Name, "backup": backup.ID})
	go s.watchCopy(c)
	s.workloadsChanged(from.ID)
	writeJSON(w, http.StatusAccepted, map[string]any{"copy": c.view()})
}

// addCopy lists it, unless the same workload is on its way already.
func (s *Server) addCopy(c *workloadCopy) bool {
	s.workloads.mu.Lock()
	defer s.workloads.mu.Unlock()
	if old := s.workloads.copies[c.source]; old != nil && old.running() {
		return false
	}
	s.workloads.copies[c.source] = c
	return true
}

// startCopy brings both devices together: the one that gets the data makes a key,
// the other one seals the secrets with it.
func (s *Server) startCopy(ctx context.Context, c *workloadCopy, backup workloads.Backup, size int64) string {
	ask := func(device, kind string, params, out any) string {
		raw, err := s.hub.Request(ctx, hub.WorkloadSlot(device), auth.GenerateID("inf"), kind, params, 30*time.Second)
		if err != nil {
			return "The device did not answer"
		}
		var res struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(raw, &res) != nil || out != nil && json.Unmarshal(raw, out) != nil {
			return "The device gave no valid answer"
		}
		if res.Error != "" {
			return strings.ToUpper(res.Error[:1]) + res.Error[1:]
		}
		return ""
	}
	var offer struct {
		Key []byte `json:"key"`
	}
	if p := ask(c.to, "copy_expect", map[string]any{"id": c.row.ID, "transfer": c.transfer, "bytes": backup.Bytes, "size": size}, &offer); p != "" {
		return c.toName + ": " + p
	}
	if p := ask(c.to, "copy_take", map[string]any{"id": c.row.ID, "transfer": c.transfer}, nil); p != "" {
		return c.toName + ": " + p
	}
	return ask(c.from, "copy_send", map[string]any{"id": c.source, "backup": backup.ID, "transfer": c.transfer, "key": offer.Key}, nil)
}

// watchCopy shows the progress and gives up when nothing moves any more.
func (s *Server) watchCopy(c *workloadCopy) {
	tick := time.NewTicker(3 * time.Second)
	defer tick.Stop()
	last, since := int64(-1), time.Now()
	for range tick.C {
		if !c.running() {
			return
		}
		if n := c.moved.Load(); n != last {
			last, since = n, time.Now()
			s.workloadsChanged(c.from)
		} else if time.Since(since) > copyPatience {
			s.endCopy(context.Background(), c, "Nothing arrived for a long time")
			return
		}
	}
}

// endCopy closes the connection between both devices. Only the first end counts.
func (s *Server) endCopy(ctx context.Context, c *workloadCopy, problem string) bool {
	c.mu.Lock()
	if c.ended {
		c.mu.Unlock()
		return false
	}
	c.ended, c.problem, c.at = true, problem, time.Now().UTC()
	c.mu.Unlock()
	err := errors.New("the copy ended")
	_, _ = c.writer.CloseWithError(err), c.reader.CloseWithError(err)
	entry := audit.Entry{ActorType: "agent", DeviceID: &c.to, Action: "workload.copied", ResourceType: "workload", ResourceID: c.row.ID,
		Outcome: "success", Details: map[string]any{"name": c.row.Name, "from_workload": c.source}}
	if problem != "" {
		entry.Action, entry.Outcome, entry.ResourceID = "workload.copy_failed", "failure", c.source
		entry.Details["reason"] = problem
	}
	s.audit.Record(context.WithoutCancel(ctx), entry)
	s.workloadsChanged(c.from)
	return true
}

// copyOf finds the copy of a request of an agent, or answers for the caller.
func (s *Server) copyOf(w http.ResponseWriter, r *http.Request) (*workloadCopy, model.Device, bool) {
	dev, ok := s.workloadAgent(r)
	if !ok {
		writeError(w, http.StatusUnauthorized, "invalid_agent_token", "Invalid or revoked workload token")
		return nil, dev, false
	}
	if c := s.runningCopy(r.PathValue("transfer"), dev.ID); c != nil {
		return c, dev, true
	}
	writeError(w, http.StatusNotFound, "not_found", "Orbit does not know this copy, or it has ended")
	return nil, dev, false
}

func (s *Server) runningCopy(transfer, device string) *workloadCopy {
	s.workloads.mu.Lock()
	defer s.workloads.mu.Unlock()
	for _, c := range s.workloads.copies {
		if c.transfer == transfer && (c.from == device || c.to == device) && c.running() {
			return c
		}
	}
	return nil
}

// arrived says whether a copy became a workload, also when core forgot the copy.
func (s *Server) arrived(ctx context.Context, device, id string) (bool, error) {
	list, err := s.store.ListWorkloads(ctx, device)
	kept, keptErr := s.store.ListKeptWorkloads(ctx, device)
	return slices.ContainsFunc(append(list, kept...), func(w store.WorkloadRow) bool { return w.ID == id }), errors.Join(err, keptErr)
}

// once lets each side use its half of the connection a single time.
func (c *workloadCopy) once(used *bool) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	first := !*used
	*used = true
	return first
}

func (s *Server) handleSendCopy(w http.ResponseWriter, r *http.Request) {
	c, dev, ok := s.copyOf(w, r)
	if !ok {
		return
	}
	if dev.ID != c.from || !c.once(&c.sending) {
		writeError(w, http.StatusNotFound, "not_found", "Orbit does not know this copy, or it has ended")
		return
	}
	// What comes after the announced size, the names and the secrets is refused.
	n, err := io.Copy(countingWriter{c}, io.LimitReader(r.Body, c.total+64<<20))
	if err == nil && n >= c.total+64<<20 {
		err = errors.New("it is larger than announced")
	}
	_ = c.writer.CloseWithError(err)
	if err != nil {
		writeError(w, http.StatusConflict, "copy_failed", "The other device did not take the copy")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

type countingWriter struct{ c *workloadCopy }

func (w countingWriter) Write(b []byte) (int, error) {
	n, err := w.c.writer.Write(b)
	w.c.moved.Add(int64(n))
	return n, err
}

func (s *Server) handleFetchCopy(w http.ResponseWriter, r *http.Request) {
	c, dev, ok := s.copyOf(w, r)
	if !ok {
		return
	}
	if dev.ID != c.to || !c.once(&c.fetching) {
		writeError(w, http.StatusNotFound, "not_found", "Orbit does not know this copy, or it has ended")
		return
	}
	stop := context.AfterFunc(r.Context(), func() { _ = c.reader.CloseWithError(errors.New("the other device is gone")) })
	defer stop()
	w.Header().Set("Content-Type", "application/octet-stream")
	w.WriteHeader(http.StatusOK)
	_ = http.NewResponseController(w).Flush() // the data may take a moment
	if _, err := io.Copy(w, c.reader); err != nil {
		_ = c.reader.CloseWithError(err)
		panic(http.ErrAbortHandler) // half of it must not look like all
	}
}

// handleCopyResult hears from either side how it ended. Only the device that has
// the data can say that it worked. It deletes the data when the answer is 404, so
// that answer has to be right even if the first one was lost or core restarted.
func (s *Server) handleCopyResult(w http.ResponseWriter, r *http.Request) {
	dev, ok := s.workloadAgent(r)
	if !ok {
		writeError(w, http.StatusUnauthorized, "invalid_agent_token", "Invalid or revoked workload token")
		return
	}
	var req struct {
		ID    string `json:"id"`
		Error string `json:"error"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_body", "Invalid JSON payload")
		return
	}
	c := s.runningCopy(r.PathValue("transfer"), dev.ID)
	if c == nil {
		switch there, err := s.arrived(r.Context(), dev.ID, req.ID); {
		case err != nil:
			writeError(w, http.StatusInternalServerError, "internal_error", "The workloads could not be loaded")
		case there:
			w.WriteHeader(http.StatusNoContent)
		default:
			writeError(w, http.StatusNotFound, "not_found", "Orbit does not know this copy, or it has ended")
		}
		return
	}
	if req.Error == "" && dev.ID != c.to {
		writeError(w, http.StatusBadRequest, "invalid_body", "Invalid JSON payload")
		return
	}
	if req.Error != "" {
		s.endCopy(r.Context(), c, dev.Name+": "+strings.ToValidUTF8(req.Error[:min(len(req.Error), 500)], ""))
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if problem := s.finishCopy(r.Context(), c); problem != "" {
		if s.endCopy(r.Context(), c, problem) {
			_, _ = s.hub.Request(context.WithoutCancel(r.Context()), hub.WorkloadSlot(c.to), auth.GenerateID("inf"), "copy_drop", map[string]any{"id": c.row.ID}, 30*time.Second)
		}
		w.WriteHeader(http.StatusNoContent)
		return
	}
	s.endCopy(r.Context(), c, "")
	s.pushWorkloads(r.Context(), c.to)
	w.WriteHeader(http.StatusNoContent)
}

// finishCopy makes a workload of the data that arrived. It starts private, with
// ports that are free on its device.
func (s *Server) finishCopy(ctx context.Context, c *workloadCopy) string {
	s.workloads.change.Lock()
	defer s.workloads.change.Unlock()
	dev, err := s.store.GetDevice(ctx, c.to)
	if err != nil {
		return "The other device is not in Orbit any more"
	}
	account, err := s.workloadAccount(ctx, dev)
	list, listErr := s.store.ListWorkloads(ctx, c.to)
	if err != nil || listErr != nil {
		return "The workloads could not be loaded"
	}
	if slices.ContainsFunc(list, func(o store.WorkloadRow) bool { return o.ID == c.row.ID }) {
		return "" // it was reported twice
	}
	row := c.row
	row.Containers = cloneContainers(row.Containers)
	hosts, doors := usedPorts(list)
	if row.Access, err = workloads.Connect(row.Containers, workloads.Ways(row.Containers, row.Access), hosts, doors); err != nil {
		return err.Error()
	}
	if room(account, list, row.MemoryMB()) != "" {
		row.Wanted = workloads.Stopped // the data is there; somebody can make room later
	}
	if err := s.store.CreateWorkload(ctx, row); err != nil {
		return "The workload could not be saved"
	}
	return ""
}

func cloneContainers(list []workloads.Container) []workloads.Container {
	out := slices.Clone(list)
	for i := range out {
		out[i].Ports = slices.Clone(out[i].Ports)
	}
	return out
}

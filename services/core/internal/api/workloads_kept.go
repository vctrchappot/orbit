package api

// Workloads that were removed while their data stayed on the device. They can
// come back with it, or it can be deleted for good.

import (
	"errors"
	"net/http"
	"slices"
	"time"

	"github.com/vctr/compute-hub/services/core/internal/model"
	"github.com/vctr/compute-hub/services/core/internal/store"
	"github.com/vctr/compute-hub/services/core/internal/workloads"
)

type keptView struct {
	ID       string    `json:"id"`
	Name     string    `json:"name"`
	Template string    `json:"template"`
	KeptAt   time.Time `json:"kept_at"`
	MemoryMB int       `json:"memory_mb"`
}

func (s *Server) kept(w http.ResponseWriter, r *http.Request) (store.WorkloadRow, bool) {
	list, err := s.store.ListKeptWorkloads(r.Context(), r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to load the workloads")
		return store.WorkloadRow{}, false
	}
	i := slices.IndexFunc(list, func(row store.WorkloadRow) bool { return row.ID == r.PathValue("workload") })
	if i < 0 {
		writeError(w, http.StatusNotFound, "not_found", "There is no such data on this device")
		return store.WorkloadRow{}, false
	}
	return list[i], serviceMayChange(w, r, list[i])
}

// handleBringBack installs a workload again under its old id, so that it finds its
// data, secrets and backups.
func (s *Server) handleBringBack(w http.ResponseWriter, r *http.Request) {
	dev, ok := s.workloadDevice(w, r)
	if !ok {
		return
	}
	var req struct {
		Password string `json:"password"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_body", "Invalid JSON payload")
		return
	}
	if !s.confirmPassword(w, r, req.Password) {
		return
	}
	s.bringBack(w, r, dev)
}

func (s *Server) bringBack(w http.ResponseWriter, r *http.Request, dev model.Device) {
	s.workloads.change.Lock()
	defer s.workloads.change.Unlock()
	row, ok := s.kept(w, r)
	if !ok {
		return
	}
	if serviceFrom(r) != nil && (!s.stillApproved(w, r, row) || !s.withinQuota(w, r, row, true)) {
		return
	}
	account, ok := s.readyAccount(w, r, dev, row.Template == "", featuresFor(row.Workload)...)
	if !ok {
		return
	}
	list, err := s.store.ListWorkloads(r.Context(), dev.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to load the workloads")
		return
	}
	if msg := room(account, list, row.MemoryMB()); msg != "" {
		writeError(w, http.StatusConflict, "no_room", msg)
		return
	}
	// Others may have its ports by now.
	hosts, doors := usedPorts(list)
	ways := workloads.Ways(row.Containers, row.Access)
	if row.Access, err = workloads.Connect(row.Containers, ways, hosts, doors); err == nil {
		row.Wanted, row.DeleteData = workloads.Running, false
		row.Revision++
		err = row.Validate()
	}
	if err != nil {
		writeError(w, http.StatusConflict, "invalid_workload", err.Error())
		return
	}
	if !s.saveKept(w, r, row) {
		return
	}
	s.auditSecurity(r, dev.ID, "workload.brought_back", "workload", row.ID, map[string]any{"name": row.Name})
	s.pushWorkloads(r.Context(), dev.ID)
	s.answerWorkload(w, r, http.StatusAccepted, row)
}

// handleDeleteKept asks the device to delete the data. The entry stays in the list
// of workloads until the device says that it is gone.
func (s *Server) handleDeleteKept(w http.ResponseWriter, r *http.Request) {
	if !confirmed(w, r, "Deleting the data for good") {
		return
	}
	s.workloads.change.Lock()
	defer s.workloads.change.Unlock()
	row, ok := s.kept(w, r)
	if !ok {
		return
	}
	row.DeleteData = true
	row.Revision++
	if !s.saveKept(w, r, row) {
		return
	}
	s.auditSecurity(r, row.DeviceID, "workload.data_deleted", "workload", row.ID, map[string]any{"name": row.Name})
	s.pushWorkloads(r.Context(), row.DeviceID)
	w.WriteHeader(http.StatusAccepted)
}

func (s *Server) saveKept(w http.ResponseWriter, r *http.Request, row store.WorkloadRow) bool {
	err := s.store.TakeKeptWorkload(r.Context(), row)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusConflict, "changed_meanwhile", "Somebody else already changed this. Reload the page.")
	} else if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to save the change")
	}
	return err == nil
}

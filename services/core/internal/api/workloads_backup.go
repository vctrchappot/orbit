package api

// Copies of the data of a workload. The device makes and keeps them; the control
// plane only asks, so nothing here can claim a backup that is not there.

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/vctr/compute-hub/services/core/internal/auth"
	"github.com/vctr/compute-hub/services/core/internal/hub"
	"github.com/vctr/compute-hub/services/core/internal/model"
	"github.com/vctr/compute-hub/services/core/internal/notify"
	"github.com/vctr/compute-hub/services/core/internal/store"
	"github.com/vctr/compute-hub/services/core/internal/workloads"
)

// defaultBackupHour is when most people sleep.
const defaultBackupHour = 4

// askBackup sends a question about backups and answers for the caller when the
// device cannot or will not do it.
func (s *Server) askBackup(w http.ResponseWriter, r *http.Request, row store.WorkloadRow, kind string, params map[string]string, out any) bool {
	params["id"] = row.ID
	raw, err := s.hub.Request(r.Context(), hub.WorkloadSlot(row.DeviceID), auth.GenerateID("inf"), kind, params, 30*time.Second)
	if errors.Is(err, hub.ErrAgentOffline) {
		writeError(w, http.StatusConflict, "device_offline", "The workload agent of this device is offline")
		return false
	}
	if err != nil {
		writeError(w, http.StatusGatewayTimeout, "no_answer", "The device did not answer")
		return false
	}
	var failed struct {
		Error string `json:"error"`
	}
	if json.Unmarshal(raw, &failed) != nil || failed.Error != "" || out != nil && json.Unmarshal(raw, out) != nil {
		if failed.Error == "unknown request" {
			failed.Error = "The agent of this device is too old for backups. Update it first."
		}
		if failed.Error == "" {
			failed.Error = "the device gave no valid answer"
		}
		writeError(w, http.StatusConflict, "backup_refused", strings.ToUpper(failed.Error[:1])+failed.Error[1:])
		return false
	}
	return true
}

func (s *Server) handleListBackups(w http.ResponseWriter, r *http.Request) {
	row, ok := s.workload(w, r)
	if !ok {
		return
	}
	var res struct {
		Backups []workloads.Backup `json:"backups"`
	}
	if s.askBackup(w, r, row, "workload_backups", map[string]string{}, &res) {
		writeJSON(w, http.StatusOK, map[string]any{"backups": append([]workloads.Backup{}, res.Backups...)})
	}
}

// backupAction asks the device to do one thing with a backup. It answers as soon
// as it has started; the reports show the rest.
func (s *Server) backupAction(action, audited, confirm string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if confirm != "" && !confirmed(w, r, confirm) {
			return
		}
		row, ok := s.workload(w, r)
		if !ok {
			return
		}
		name := r.PathValue("backup")
		if action != "create" && !workloads.ValidBackupID(name) {
			writeError(w, http.StatusNotFound, "not_found", "Backup not found")
			return
		}
		if !s.askBackup(w, r, row, "workload_backup", map[string]string{"action": action, "backup": name}, nil) {
			return
		}
		s.auditSecurity(r, row.DeviceID, audited, "workload", row.ID, map[string]any{"name": row.Name, "backup": name})
		s.workloadsChanged(row.DeviceID)
		w.WriteHeader(http.StatusAccepted)
	}
}

// handleBackupPlan sets or clears the hour of the daily backup.
func (s *Server) handleBackupPlan(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Hour *int `json:"hour"`
	}
	if err := decodeJSON(r, &req); err != nil || req.Hour != nil && (*req.Hour < 0 || *req.Hour > 23) {
		writeError(w, http.StatusBadRequest, "invalid_body", "The hour must be 0 to 23, or null for no daily backup")
		return
	}
	s.planBackup(w, r, req.Hour, http.StatusOK)
}

func (s *Server) planBackup(w http.ResponseWriter, r *http.Request, hour *int, status int) {
	s.workloads.change.Lock()
	defer s.workloads.change.Unlock()
	row, ok := s.workload(w, r)
	if !ok {
		return
	}
	err := s.store.SetWorkloadBackupHour(r.Context(), row.DeviceID, row.ID, hour)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusConflict, "being_removed", "This workload is being removed")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to save the change")
		return
	}
	s.auditSecurity(r, row.DeviceID, "workload.backup_planned", "workload", row.ID, map[string]any{"name": row.Name, "hour": hour})
	s.pushWorkloads(r.Context(), row.DeviceID)
	row.BackupHour, row.Revision = hour, row.Revision+1
	s.answerWorkload(w, r, status, row)
}

// workloadProblems finds applications that failed and backups that did not work.
func (s *Server) workloadProblems(ctx context.Context, out findings, d model.Device) error {
	list, err := s.store.ListWorkloads(ctx, d.ID)
	if err != nil {
		return err
	}
	s.workloads.mu.Lock()
	rep, known := s.workloads.reports[d.ID]
	s.workloads.mu.Unlock()
	for _, row := range list {
		app, backup := "app:"+d.ID+":"+row.ID, "app-backup:"+d.ID+":"+row.ID
		i := slices.IndexFunc(rep.Workloads, func(e workloads.Entry) bool { return e.ID == row.ID && e.Revision == row.Revision })
		if !known || i < 0 {
			out.unknown[app], out.unknown[backup] = true, true
			continue
		}
		e, url := rep.Workloads[i], "/services/"+d.ID+"/"+row.ID
		if e.State == "failed" && row.Wanted == workloads.Running {
			out.problems[app] = problem{hold: time.Minute, Message: notify.Message{
				Kind: model.NotifyService, Title: row.Name + " failed on " + d.Name, Body: e.Message, URL: url,
			}}
		} else if e.State != workloads.Running && e.State != workloads.Stopped && row.Wanted == workloads.Running {
			out.unknown[app] = true // on its way, or not well yet
		}
		if e.BackupProblem != "" {
			out.problems[backup] = problem{Message: notify.Message{
				Kind: model.NotifyService, Title: "The backup of " + row.Name + " did not work", Body: e.BackupProblem, URL: url,
			}}
		}
		if u := row.LastUpdate; u != nil && !u.OK && time.Since(u.At) < 24*time.Hour {
			out.problems["app-update:"+d.ID+":"+row.ID+":"+u.At.Format(time.RFC3339)] = problem{Message: notify.Message{
				Kind: model.NotifyService, Title: "The update of " + row.Name + " did not work", Body: "The version from before runs on. " + u.Message, URL: url,
			}}
		}
	}
	return nil
}

// recordUsage keeps what a workload uses for its history.
func (s *Server) recordUsage(ctx context.Context, deviceID string, e workloads.Entry) {
	var load store.WorkloadLoad
	for _, u := range e.Usage {
		if u.CPUPercent == nil {
			return // it has just started
		}
		load.CPU += max(*u.CPUPercent, 0)
		load.Memory += max(float64(u.MemoryBytes), 0)
		if u.NetworkRate != nil {
			load.Network += max(*u.NetworkRate, 0)
		}
	}
	if len(e.Usage) == 0 {
		return
	}
	if err := s.store.RecordWorkloadLoad(ctx, deviceID, e.ID, time.Now(), load); err != nil {
		s.logger.Warn("the usage of a workload could not be saved", "workload", e.ID, "error", err)
	}
}

// workloadHistory is what a workload used over the range of the request.
type workloadHistory struct {
	name     string
	from, to time.Time
	bucket   time.Duration
	points   []store.WorkloadPoint
}

func (s *Server) workloadHistory(w http.ResponseWriter, r *http.Request) (h workloadHistory, ok bool) {
	if h.name = r.URL.Query().Get("range"); h.name == "" {
		h.name = "1h"
	}
	spec, ok := store.HistoryRanges[h.name]
	if !ok {
		writeError(w, http.StatusBadRequest, "invalid_range", "range must be one of 1h, 6h, 24h, 7d")
		return h, false
	}
	row, ok := s.workload(w, r)
	if !ok {
		return h, false
	}
	h.to = time.Now().UTC()
	h.from, h.bucket = h.to.Add(-spec.Span), max(spec.Bucket, time.Minute)
	var err error
	if h.points, err = s.store.WorkloadHistory(r.Context(), row.ID, h.from, h.bucket); err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to load the history")
		return h, false
	}
	return h, true
}

// handleWorkloadUsage returns the history of what a workload used.
func (s *Server) handleWorkloadUsage(w http.ResponseWriter, r *http.Request) {
	if h, ok := s.workloadHistory(w, r); ok {
		writeJSON(w, http.StatusOK, map[string]any{"range": h.name, "bucket_seconds": int(h.bucket.Seconds()), "from": h.from, "to": h.to, "points": h.points})
	}
}

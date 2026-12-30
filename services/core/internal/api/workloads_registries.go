package api

// Logins for private registries. The device keeps them; core passes them on once
// and stores neither the password nor the list.

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/vctr/compute-hub/services/core/internal/auth"
	"github.com/vctr/compute-hub/services/core/internal/hub"
	"github.com/vctr/compute-hub/services/core/internal/model"
	"github.com/vctr/compute-hub/services/core/internal/store"
	"github.com/vctr/compute-hub/services/core/internal/workloads"
)

func (s *Server) handleListRegistries(w http.ResponseWriter, r *http.Request) {
	dev, ok := s.workloadDevice(w, r)
	if !ok {
		return
	}
	s.workloads.mu.Lock()
	rep := s.workloads.reports[dev.ID]
	s.workloads.mu.Unlock()
	writeJSON(w, http.StatusOK, map[string]any{"registries": append([]workloads.Registry{}, rep.Registries...)})
}

func (s *Server) handleSaveRegistry(w http.ResponseWriter, r *http.Request) {
	dev, ok := s.workloadDevice(w, r)
	if !ok {
		return
	}
	var req struct {
		// Password is that of the administrator, Secret that of the registry.
		Password string `json:"password"`
		Host     string `json:"host"`
		Username string `json:"username"`
		Secret   string `json:"secret"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_body", "Invalid JSON payload")
		return
	}
	if !s.confirmPassword(w, r, req.Password) {
		return
	}
	host, ok := s.saveRegistry(w, r, dev, req.Host, req.Username, req.Secret)
	if !ok {
		return
	}
	// Whoever had it, this login now belongs to the people who use Orbit.
	if err := s.store.SetServiceRegistry(r.Context(), store.ServiceRegistry{DeviceID: dev.ID, Host: host}); err != nil {
		s.logger.Error("the owner of a registry login could not be saved", "host", host, "error", err)
	}
	w.WriteHeader(http.StatusNoContent)
}

// saveRegistry hands a login to the device, or answers for the caller.
func (s *Server) saveRegistry(w http.ResponseWriter, r *http.Request, dev model.Device, address, username, secret string) (string, bool) {
	host, valid := workloads.RegistryHost(address)
	if !valid {
		writeError(w, http.StatusBadRequest, "invalid_registry", "Enter the address of a registry on the internet, such as ghcr.io")
		return "", false
	}
	if !workloads.ValidLogin(username, secret) {
		writeError(w, http.StatusBadRequest, "invalid_login", "Enter a user name without a colon and a password or token")
		return "", false
	}
	if _, ok := s.readyAccount(w, r, dev, true, workloads.FeatureRegistries); !ok {
		return "", false
	}
	if !s.askRegistry(w, r.Context(), dev.ID, "registry_save", map[string]string{"host": host, "username": username, "password": secret}) {
		return "", false
	}
	s.auditSecurity(r, dev.ID, "workloads.registry_saved", "workload_registry", host, map[string]any{"username": username})
	return host, true
}

func (s *Server) handleDeleteRegistry(w http.ResponseWriter, r *http.Request) {
	dev, ok := s.workloadDevice(w, r)
	if !ok || !confirmed(w, r, "Deleting a login") {
		return
	}
	host, valid := workloads.RegistryHost(r.PathValue("host"))
	if !valid {
		writeError(w, http.StatusNotFound, "not_found", "Registry not found")
		return
	}
	if !s.askRegistry(w, r.Context(), dev.ID, "registry_delete", map[string]string{"host": host}) {
		return
	}
	if err := s.store.SetServiceRegistry(r.Context(), store.ServiceRegistry{DeviceID: dev.ID, Host: host}); err != nil {
		s.logger.Error("the owner of a registry login could not be deleted", "host", host, "error", err)
	}
	s.auditSecurity(r, dev.ID, "workloads.registry_deleted", "workload_registry", host, nil)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) askRegistry(w http.ResponseWriter, ctx context.Context, deviceID, kind string, params map[string]string) bool {
	raw, err := s.hub.Request(ctx, hub.WorkloadSlot(deviceID), auth.GenerateID("inf"), kind, params, 60*time.Second)
	if err != nil {
		writeError(w, http.StatusConflict, "device_offline", "The workload agent of this device did not answer")
		return false
	}
	var res struct {
		Error string `json:"error"`
	}
	if json.Unmarshal(raw, &res) != nil || res.Error != "" {
		if res.Error == "" {
			res.Error = "the device gave no valid answer"
		}
		writeError(w, http.StatusBadRequest, "registry_refused", strings.ToUpper(res.Error[:1])+res.Error[1:])
		return false
	}
	return true
}

package api

// Applications that administrators saved for later. A template does nothing by
// itself: installing from it needs the same checks and the password as always.

import (
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/vctr/compute-hub/services/core/internal/auth"
	"github.com/vctr/compute-hub/services/core/internal/store"
	"github.com/vctr/compute-hub/services/core/internal/workloads"
)

const maxOwnTemplates = 200

func (s *Server) handleListOwnTemplates(w http.ResponseWriter, r *http.Request) {
	list, err := s.store.ListOwnTemplates(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to load the templates")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"templates": list})
}

// handleSaveOwnTemplate creates one, or replaces the one in the path.
func (s *Server) handleSaveOwnTemplate(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name        string                `json:"name"`
		Description string                `json:"description"`
		Containers  []workloads.Container `json:"containers"`
		Access      []workloads.Way       `json:"access"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_body", "Invalid JSON payload")
		return
	}
	list, err := s.store.ListOwnTemplates(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to load the templates")
		return
	}
	now, id := time.Now().UTC(), r.PathValue("template")
	t := store.OwnTemplate{ID: auth.GenerateID("tpl"), CreatedBy: userFromCtx(r).Email, CreatedAt: now}
	if id != "" {
		i := slices.IndexFunc(list, func(o store.OwnTemplate) bool { return o.ID == id })
		if i < 0 {
			writeError(w, http.StatusNotFound, "not_found", "This template does not exist")
			return
		}
		t = list[i]
	} else if len(list) >= maxOwnTemplates {
		writeError(w, http.StatusConflict, "too_many", "There are too many templates. Delete some first.")
		return
	}
	for i := range req.Containers {
		withDefaults(&req.Containers[i])
	}
	t.Name, t.Description, t.UpdatedAt = strings.TrimSpace(req.Name), strings.TrimSpace(req.Description), now
	t.Containers, t.Access = req.Containers, append([]workloads.Way{}, req.Access...)
	if err := checkTemplate(t); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_workload", err.Error())
		return
	}
	if err := s.store.SaveOwnTemplate(r.Context(), t, id != ""); err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to save the template")
		return
	}
	s.auditSecurity(r, "", "workload_template.saved", "workload_template", t.ID, map[string]any{"name": t.Name})
	writeJSON(w, http.StatusOK, map[string]any{"template": t})
}

// checkTemplate holds a template to the rules of what is made from it, and takes
// out the loopback ports, which every device gives anew.
func checkTemplate(t store.OwnTemplate) error {
	if len(t.Description) > 500 {
		return errors.New("the description may have up to 500 characters")
	}
	if _, err := workloads.Connect(t.Containers, t.Access, nil, nil); err != nil {
		return err
	}
	err := workloads.Workload{ID: "wl_template0000", Name: t.Name, Revision: 1, Wanted: workloads.Stopped, Containers: t.Containers}.Validate()
	for i := range t.Containers {
		for j := range t.Containers[i].Ports {
			t.Containers[i].Ports[j].Host = 0
		}
	}
	return err
}

func (s *Server) handleDeleteOwnTemplate(w http.ResponseWriter, r *http.Request) {
	if !confirmed(w, r, "Deleting a template") {
		return
	}
	id := r.PathValue("template")
	if err := s.store.DeleteOwnTemplate(r.Context(), id); errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "not_found", "This template does not exist")
		return
	} else if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to delete the template")
		return
	}
	s.auditSecurity(r, "", "workload_template.deleted", "workload_template", id, nil)
	w.WriteHeader(http.StatusNoContent)
}

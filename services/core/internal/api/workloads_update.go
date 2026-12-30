package api

// Newer versions of images. Core finds out what there is and says what it wants;
// the device saves the data, tries the new version and goes back by itself.

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/vctr/compute-hub/services/core/internal/audit"
	"github.com/vctr/compute-hub/services/core/internal/auth"
	"github.com/vctr/compute-hub/services/core/internal/hub"
	"github.com/vctr/compute-hub/services/core/internal/model"
	"github.com/vctr/compute-hub/services/core/internal/store"
	"github.com/vctr/compute-hub/services/core/internal/workloads"
)

type updateView struct {
	Container string `json:"container"`
	// Tag is the version that was looked for; empty when none is known.
	Tag       string `json:"tag,omitempty"`
	Current   string `json:"current"`
	Newest    string `json:"newest,omitempty"`
	Available bool   `json:"available"`
	// DownloadMB is the compressed size.
	DownloadMB int    `json:"download_mb,omitempty"`
	Error      string `json:"error,omitempty"`
}

func repo(image string) string {
	name, _, _ := strings.Cut(image, "@")
	return name
}

// lookUp asks the device what an image is right now.
func (s *Server) lookUp(ctx context.Context, deviceID, image string) (info workloads.ImageInfo, err error) {
	raw, err := s.hub.Request(ctx, hub.WorkloadSlot(deviceID), auth.GenerateID("inf"), "image_info", map[string]string{"image": image}, 25*time.Second)
	if err != nil {
		return info, errors.New("The device did not answer")
	}
	if json.Unmarshal(raw, &info) != nil {
		return info, errors.New("The device gave no valid answer")
	}
	if info.Error != "" {
		return info, errors.New("The image was not found: " + info.Error)
	}
	return info, nil
}

// newest compares what is installed with the registry, or for an application
// from a template with the version that this Orbit ships. versions are other
// tags to look for, by container.
func (s *Server) newest(ctx context.Context, row store.WorkloadRow, versions map[string]string) []updateView {
	out := make([]updateView, len(row.Containers))
	tpl, _ := workloads.FindTemplate(row.Template)
	var wg sync.WaitGroup
	for i, c := range row.Containers {
		v := &out[i]
		*v = updateView{Container: c.Name, Tag: c.Tag, Current: c.Image}
		if row.Template != "" {
			if j := slices.IndexFunc(tpl.Containers, func(t workloads.Container) bool { return t.Name == c.Name }); j >= 0 {
				v.Newest, v.Available = tpl.Containers[j].Image, tpl.Containers[j].Image != c.Image
			}
			continue
		}
		if tag := strings.TrimSpace(versions[c.Name]); tag != "" {
			v.Tag = tag
		}
		if v.Tag == "" {
			v.Error = "Orbit does not know which version this is. Enter one to look for."
			continue
		}
		wg.Go(func() {
			info, err := s.lookUp(ctx, row.DeviceID, repo(c.Image)+":"+v.Tag)
			if err == nil && repo(info.Image) != repo(c.Image) {
				err = errors.New("This is not a version of the same image")
			}
			if err != nil {
				v.Error = err.Error()
				return
			}
			v.Newest, v.DownloadMB, v.Available = info.Image, info.DownloadMB, info.Image != c.Image
		})
	}
	wg.Wait()
	return out
}

// handleFindUpdate only looks; nothing changes.
func (s *Server) handleFindUpdate(w http.ResponseWriter, r *http.Request) {
	dev, ok := s.workloadDevice(w, r)
	if !ok {
		return
	}
	row, ok := s.workload(w, r)
	if !ok {
		return
	}
	if _, ok := s.readyAccount(w, r, dev, row.Template == "", workloads.FeatureUpdates); !ok {
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"containers": s.newest(r.Context(), row, nil)})
}

// handleUpdateWorkload needs the password like installing does: a tag may have
// become any program since then.
func (s *Server) handleUpdateWorkload(w http.ResponseWriter, r *http.Request) {
	dev, ok := s.workloadDevice(w, r)
	if !ok {
		return
	}
	var req struct {
		Password string `json:"password"`
		Confirm  bool   `json:"confirm"`
		// Versions are tags by container, to move to another version than before.
		Versions map[string]string `json:"versions"`
		// Back is the id of a version that ran before, to return to it.
		Back int64 `json:"back"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_body", "Invalid JSON payload")
		return
	}
	if !req.Confirm {
		writeError(w, http.StatusBadRequest, "confirmation_required", "An update stops the workload for a moment and requires confirm=true")
		return
	}
	if !s.confirmPassword(w, r, req.Password) {
		return
	}
	row, ok := s.workload(w, r)
	if !ok {
		return
	}
	if _, ok := s.readyAccount(w, r, dev, row.Template == "", workloads.FeatureUpdates); !ok {
		return
	}
	if !updatable(w, row) {
		return
	}
	for name := range req.Versions {
		if row.Template != "" || !slices.ContainsFunc(row.Containers, func(c workloads.Container) bool { return c.Name == name }) {
			writeError(w, http.StatusBadRequest, "invalid_options", "There is no container "+name+" whose version can be chosen")
			return
		}
	}
	var found []updateView
	if req.Back != 0 {
		if len(req.Versions) > 0 {
			writeError(w, http.StatusBadRequest, "invalid_options", "Choose either a version that ran before or another one")
			return
		}
		i := slices.IndexFunc(row.Previous, func(p store.PastVersion) bool { return p.ID == req.Back })
		if i < 0 || !fitsAgain(row, row.Previous[i]) {
			writeError(w, http.StatusNotFound, "not_found", "Orbit does not know this version any more")
			return
		}
		for _, c := range row.Containers {
			old := row.Previous[i].Images[c.Name]
			found = append(found, updateView{Container: c.Name, Tag: old.Tag, Current: c.Image, Newest: old.Image, Available: old.Image != c.Image})
		}
	} else {
		found = s.newest(r.Context(), row, req.Versions)
	}
	s.startUpdate(w, r, dev, row, found, req.Versions, req.Back != 0, "")
}

// startUpdate asks the device to try what was found. row is the workload that the
// decision was about; when it changed since, nothing happens.
func (s *Server) startUpdate(w http.ResponseWriter, r *http.Request, dev model.Device, row store.WorkloadRow, found []updateView, versions map[string]string, back bool, blueprint string) {

	s.workloads.change.Lock()
	defer s.workloads.change.Unlock()
	now, ok := s.workload(w, r)
	if !ok {
		return
	}
	if now.Revision != row.Revision {
		writeError(w, http.StatusConflict, "changed_meanwhile", "This workload was changed in the meantime. Try again.")
		return
	}
	row.Access = now.Access // who may use it can change without a new revision
	previous, details := map[string]workloads.Version{}, map[string]string{}
	row.Containers = slices.Clone(row.Containers)
	for i, v := range found {
		c := &row.Containers[i]
		// A container without a known version stays as it is, one that was asked for must work.
		if v.Error != "" && (v.Tag != "" || versions[c.Name] != "") {
			writeError(w, http.StatusBadRequest, "image_unknown", c.Name+": "+v.Error)
			return
		}
		if v.Available {
			previous[c.Name] = workloads.Version{Image: c.Image, Tag: c.Tag}
			c.Image, c.Tag = v.Newest, v.Tag
			details[c.Name] = c.Image
		}
	}
	if len(previous) == 0 {
		writeError(w, http.StatusConflict, "up_to_date", "There is no newer version")
		return
	}
	row.Revision++
	row.Update = &workloads.Update{Revision: row.Revision, Previous: previous}
	row.BlueprintID, row.BlueprintBefore = blueprint, row.BlueprintID
	if serviceFrom(r) != nil && !s.stillApproved(w, r, row) {
		return
	}
	if err := row.Validate(); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_workload", err.Error())
		return
	}
	if err := s.store.ChangeWorkload(r.Context(), row); err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to save the change")
		return
	}
	s.auditSecurity(r, dev.ID, "workload.update_started", "workload", row.ID, map[string]any{"name": row.Name, "images": details, "back": back})
	s.pushWorkloads(r.Context(), dev.ID)
	s.answerWorkload(w, r, http.StatusAccepted, row)
}

// fitsAgain reports whether an earlier version belongs to the same images of the
// same containers. After other changes it says nothing any more.
func fitsAgain(row store.WorkloadRow, p store.PastVersion) bool {
	changed := false
	for _, c := range row.Containers {
		old, ok := p.Images[c.Name]
		if !ok || repo(old.Image) != repo(c.Image) {
			return false
		}
		changed = changed || old.Image != c.Image
	}
	return changed
}

// updatable answers for the caller when an update could not prove itself now.
func updatable(w http.ResponseWriter, row store.WorkloadRow) bool {
	if row.Update != nil {
		writeError(w, http.StatusConflict, "being_updated", "An update of this workload is not finished yet")
		return false
	}
	if row.Wanted != workloads.Running {
		writeError(w, http.StatusConflict, "not_running", "Start it first: Orbit only keeps a new version that runs well")
		return false
	}
	return true
}

// finishUpdate takes over how an update ended on the device. What failed is no
// wish any more: otherwise a device that is set up again would try it once more.
func (s *Server) finishUpdate(ctx context.Context, deviceID, id string, res workloads.UpdateResult) {
	s.workloads.change.Lock()
	defer s.workloads.change.Unlock()
	list, err := s.store.ListWorkloads(ctx, deviceID)
	if err != nil {
		return
	}
	i := slices.IndexFunc(list, func(row store.WorkloadRow) bool { return row.ID == id })
	if i >= 0 && list[i].Wanted == workloads.Removed {
		return // it counts again if somebody brings it back
	}
	if i < 0 || list[i].Update == nil || list[i].Update.Revision != res.Revision {
		s.updateEnded(id, res.Revision)
		return
	}
	row := list[i]
	before := row.Before()
	if !res.OK {
		row.Workload, row.BlueprintID = before, row.BlueprintBefore
	}
	row.BlueprintBefore = ""
	row.Update, row.LastUpdate = nil, &res
	row.Revision++
	row.Remember(before.Containers, time.Now())
	if err := s.store.ChangeWorkload(ctx, row); err != nil {
		s.logger.Error("the end of an update could not be saved", "workload", id, "error", err)
		return
	}
	entry := audit.Entry{ActorType: "agent", DeviceID: &deviceID, Action: "workload.updated", ResourceType: "workload", ResourceID: id,
		Outcome: "success", Details: map[string]any{"name": row.Name}}
	if !res.OK {
		entry.Action, entry.Outcome = "workload.update_undone", "failure"
		entry.Details["reason"] = res.Message
	}
	s.audit.Record(ctx, entry)
	s.updateEnded(id, res.Revision)
	s.pushWorkloads(ctx, deviceID)
}

// updateEnded keeps the same report from being looked at again and again.
func (s *Server) updateEnded(id string, revision int64) {
	s.workloads.mu.Lock()
	s.workloads.ended[id] = revision
	s.workloads.mu.Unlock()
}

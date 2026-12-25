package api

// Applications that a person puts together from images of their own choice.

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/vctr/compute-hub/services/core/internal/auth"
	"github.com/vctr/compute-hub/services/core/internal/hub"
	"github.com/vctr/compute-hub/services/core/internal/store"
	"github.com/vctr/compute-hub/services/core/internal/workloads"
)

// handleWorkloadImage looks an image up, so that a person has to know only its
// name. The device asks the registry, from inside its limits; core never
// connects to an address that somebody typed.
func (s *Server) handleWorkloadImage(w http.ResponseWriter, r *http.Request) {
	dev, ok := s.workloadDevice(w, r)
	if !ok {
		return
	}
	var req struct {
		Image string `json:"image"`
	}
	if err := decodeJSON(r, &req); err != nil || strings.TrimSpace(req.Image) == "" || len(req.Image) > 300 {
		writeError(w, http.StatusBadRequest, "invalid_body", "Enter the name of an image")
		return
	}
	if _, ok := s.readyAccount(w, r, dev, true); !ok {
		return
	}
	raw, err := s.hub.Request(r.Context(), hub.WorkloadSlot(dev.ID), auth.GenerateID("inf"), "image_info",
		map[string]string{"image": strings.TrimSpace(req.Image)}, 25*time.Second)
	if err != nil {
		writeError(w, http.StatusGatewayTimeout, "no_answer", "The device did not answer")
		return
	}
	var info workloads.ImageInfo
	if json.Unmarshal(raw, &info) != nil || info.Error != "" {
		writeError(w, http.StatusBadRequest, "image_unknown", "The image was not found: "+info.Error)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"image": info})
}

// handleInstallOwn needs the password: whoever chooses the image chooses what
// program runs on the device.
func (s *Server) handleInstallOwn(w http.ResponseWriter, r *http.Request) { s.saveOwn(w, r, nil) }

// handleGetWorkload returns the settings, for changing them. Secrets are only
// names here, as everywhere.
func (s *Server) handleGetWorkload(w http.ResponseWriter, r *http.Request) {
	if row, ok := s.workload(w, r); ok {
		writeJSON(w, http.StatusOK, map[string]any{"workload": s.viewWorkload(row), "containers": row.Containers, "access": workloads.Ways(row.Containers, row.Access)})
	}
}

func (s *Server) handleEditOwn(w http.ResponseWriter, r *http.Request) {
	row, ok := s.workload(w, r)
	if !ok {
		return
	}
	if row.Template != "" {
		writeError(w, http.StatusConflict, "from_template", "The settings of an application from a template cannot be changed yet")
		return
	}
	s.saveOwn(w, r, &row)
}

func (s *Server) saveOwn(w http.ResponseWriter, r *http.Request, old *store.WorkloadRow) {
	dev, ok := s.workloadDevice(w, r)
	if !ok {
		return
	}
	var req struct {
		Password   string                `json:"password"`
		Name       string                `json:"name"`
		Containers []workloads.Container `json:"containers"`
		Access     []workloads.Way       `json:"access"`
		// Secrets by name. Orbit makes one up for an empty value.
		Secrets map[string]string `json:"secrets"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_body", "Invalid JSON payload")
		return
	}
	if !s.confirmPassword(w, r, req.Password) {
		return
	}
	images, root := []string{}, []string{}
	for i := range req.Containers {
		withDefaults(&req.Containers[i])
		images = append(images, req.Containers[i].Image)
		if req.Containers[i].Root {
			root = append(root, req.Containers[i].Name)
		}
	}
	in := installation{name: req.Name}
	var present []string
	if old != nil {
		in.change, present = old.ID, old.SecretNames()
	}
	secrets, err := fillSecrets(workloads.Workload{Containers: req.Containers}.SecretNames(), present, req.Secrets)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_secrets", err.Error())
		return
	}
	in.secrets = secrets
	in.details = map[string]any{"images": images, "secrets": slices.Sorted(maps.Keys(secrets)), "root_in_container": root}
	in.build = func(hosts, ports map[int]bool) ([]workloads.Container, []workloads.Access, error) {
		access, err := workloads.Connect(req.Containers, req.Access, hosts, ports)
		return req.Containers, access, err
	}
	s.install(w, r, dev, in)
}

// withDefaults fills in the limits that a person left out. There is always one.
func withDefaults(c *workloads.Container) {
	set := func(n *int, value int) {
		if *n == 0 {
			*n = value
		}
	}
	set(&c.MemoryMB, 512)
	set(&c.PIDs, 512)
	set(&c.StopSeconds, 30)
	if c.CPUs == 0 {
		c.CPUs = 2
	}
	if len(c.Health.Command) > 0 {
		set(&c.Health.IntervalSeconds, 30)
		set(&c.Health.StartSeconds, 300)
	}
}

// fillSecrets completes what a person entered. Secrets that the device has
// already may be left out and stay as they are.
func fillSecrets(needed, present []string, given map[string]string) (map[string]string, error) {
	for name := range given {
		if !slices.Contains(needed, name) {
			return nil, errors.New("no container uses the secret " + name)
		}
	}
	out := map[string]string{}
	for _, name := range needed {
		value, ok := given[name]
		if !ok && slices.Contains(present, name) {
			continue
		}
		if !ok {
			return nil, errors.New("the secret " + name + " is missing; leave it empty to have one made up")
		}
		if value == "" {
			value = rand.Text() + rand.Text()
		}
		if !workloads.ValidSecret(name, value) {
			return nil, errors.New("the secret " + name + " is not valid: names have small letters and digits, values up to 8192 characters")
		}
		out[name] = value
	}
	return out, nil
}

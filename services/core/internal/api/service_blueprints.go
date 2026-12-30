package api

// Blueprints: what a service wants to run, approved by an administrator. Whoever
// chooses an image or a setting chooses what runs on the device, so a credential
// alone never can. The types here are those of the contract, apart from the ones
// between core and agent, so that both can change on their own.

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/vctr/compute-hub/services/core/internal/auth"
	"github.com/vctr/compute-hub/services/core/internal/model"
	"github.com/vctr/compute-hub/services/core/internal/notify"
	"github.com/vctr/compute-hub/services/core/internal/store"
	"github.com/vctr/compute-hub/services/core/internal/workloads"
)

const (
	maxPendingBlueprints = 20
	maxBlueprints        = 500
)

type blueprintSpec struct {
	Name        string               `json:"name"`
	Version     string               `json:"version"`
	Description string               `json:"description,omitempty"`
	Containers  []blueprintContainer `json:"containers"`
	Endpoints   []blueprintEndpoint  `json:"endpoints,omitempty"`
	Parameters  []blueprintParameter `json:"parameters,omitempty"`
}

type blueprintContainer struct {
	Name        string                `json:"name"`
	Image       string                `json:"image"`
	Tag         string                `json:"tag,omitempty"`
	Args        []string              `json:"args,omitempty"`
	Env         map[string]string     `json:"env,omitempty"`
	Secrets     []workloads.SecretRef `json:"secrets,omitempty"`
	User        int                   `json:"user"`
	Root        bool                  `json:"root"`
	Writable    bool                  `json:"writable"`
	Resources   blueprintResources    `json:"resources"`
	Health      *blueprintHealth      `json:"health,omitempty"`
	Volumes     []workloads.Volume    `json:"volumes,omitempty"`
	Ports       []blueprintPort       `json:"ports,omitempty"`
	StopSeconds int                   `json:"stop_seconds"`
	StopSignal  string                `json:"stop_signal,omitempty"`
	Restart     string                `json:"restart"`
}

type blueprintResources struct {
	MemoryMB int     `json:"memory_mb"`
	CPUs     float64 `json:"cpus"`
	PIDs     int     `json:"pids"`
}

type blueprintHealth struct {
	Command         []string `json:"command"`
	IntervalSeconds int      `json:"interval_seconds"`
	StartSeconds    int      `json:"start_seconds"`
}

type blueprintPort struct {
	Port     int    `json:"port"`
	Protocol string `json:"protocol"`
}

type blueprintEndpoint struct {
	Name          string `json:"name"`
	Container     string `json:"container"`
	ContainerPort int    `json:"container_port"`
	Port          int    `json:"port"`
	Protocol      string `json:"protocol"`
	Web           bool   `json:"web"`
}

type blueprintParameter struct {
	Key       string  `json:"key"`
	Label     string  `json:"label,omitempty"`
	Container string  `json:"container"`
	Env       string  `json:"env"`
	Type      string  `json:"type"`
	Pattern   string  `json:"pattern,omitempty"`
	Min       *int    `json:"min,omitempty"`
	Max       *int    `json:"max,omitempty"`
	Default   *string `json:"default,omitempty"`
	Required  bool    `json:"required"`
}

// resourceOverrides are other limits than those of the blueprint, by container.
type resourceOverrides map[string]struct {
	MemoryMB *int     `json:"memory_mb"`
	CPUs     *float64 `json:"cpus"`
	PIDs     *int     `json:"pids"`
}

var (
	versionRE   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._+-]{0,99}$`)
	parameterRE = regexp.MustCompile(`^[a-z][a-z0-9_]{0,39}$`)
)

// normalize writes the defaults down, so that the same wish always looks the same.
func (b *blueprintSpec) normalize() {
	b.Name = strings.TrimSpace(b.Name)
	fill := func(s *string, value string) {
		if *s == "" {
			*s = value
		}
	}
	for i := range b.Containers {
		c := &b.Containers[i]
		fill(&c.Restart, "always")
		if c.StopSeconds == 0 {
			c.StopSeconds = 30
		}
		if c.Health != nil {
			if c.Health.IntervalSeconds == 0 {
				c.Health.IntervalSeconds = 30
			}
			if c.Health.StartSeconds == 0 {
				c.Health.StartSeconds = 300
			}
		}
		for j := range c.Ports {
			fill(&c.Ports[j].Protocol, "tcp")
		}
	}
	for i := range b.Endpoints {
		fill(&b.Endpoints[i].Protocol, "tcp")
	}
}

// containers and ways translate into the specification of the devices.
func (b blueprintSpec) containers() []workloads.Container {
	out := make([]workloads.Container, 0, len(b.Containers))
	for _, c := range b.Containers {
		n := workloads.Container{Name: c.Name, Image: c.Image, Tag: c.Tag, Args: slices.Clone(c.Args), Env: maps.Clone(c.Env), Secrets: slices.Clone(c.Secrets),
			User: c.User, Root: c.Root, Writable: c.Writable, MemoryMB: c.Resources.MemoryMB, CPUs: c.Resources.CPUs, PIDs: c.Resources.PIDs,
			Volumes: slices.Clone(c.Volumes), StopSeconds: c.StopSeconds, StopSignal: c.StopSignal}
		if n.Env == nil {
			n.Env = map[string]string{}
		}
		if c.Health != nil {
			n.Health = workloads.Health{Command: slices.Clone(c.Health.Command), IntervalSeconds: c.Health.IntervalSeconds, StartSeconds: c.Health.StartSeconds, Exec: true}
		}
		if c.Restart != "always" { // the specification leaves out what is normal
			n.Restart = c.Restart
		}
		for _, p := range c.Ports {
			n.Ports = append(n.Ports, workloads.Port{Container: p.Port, Protocol: p.Protocol})
		}
		out = append(out, n)
	}
	return out
}

func (b blueprintSpec) ways() []workloads.Way {
	out := []workloads.Way{}
	for _, e := range b.Endpoints {
		out = append(out, workloads.Way{Name: e.Name, Container: e.Container, ContainerPort: e.ContainerPort, Port: e.Port, Protocol: e.Protocol, Web: e.Web})
	}
	return out
}

func (b blueprintSpec) root() (names []string) {
	for _, c := range b.Containers {
		if c.Root {
			names = append(names, c.Name)
		}
	}
	return names
}

func (b blueprintSpec) images() (list []string) {
	for _, c := range b.Containers {
		list = append(list, c.Image)
	}
	return list
}

// check holds a proposal to the rules of what is made from it.
func (b blueprintSpec) check() error {
	switch {
	case !versionRE.MatchString(b.Version):
		return errors.New("the version may have letters, digits and . _ + - only")
	case len(b.Description) > 500:
		return errors.New("the description may have up to 500 characters")
	case len(b.Endpoints) > 40 || len(b.Parameters) > 50 || len(b.Containers) > 8:
		return errors.New("too many containers, endpoints or parameters")
	}
	for _, c := range b.Containers {
		if c.Resources.MemoryMB == 0 || c.Resources.CPUs == 0 || c.Resources.PIDs == 0 {
			return fmt.Errorf("container %q: resources need memory_mb, cpus and pids", c.Name)
		}
		if c.Health != nil && len(c.Health.Command) == 0 {
			return fmt.Errorf("container %q: the health check needs a command", c.Name)
		}
		if !slices.Contains([]string{"always", workloads.RestartOnFailure, workloads.RestartNever}, c.Restart) {
			return fmt.Errorf("container %q: restart must be always, on-failure or no", c.Name)
		}
		for _, p := range c.Ports {
			if p.Protocol != "tcp" && p.Protocol != workloads.UDP {
				return fmt.Errorf("container %q: the protocol must be tcp or udp", c.Name)
			}
		}
	}
	containers, keys := b.containers(), map[string]bool{}
	for _, p := range b.Parameters {
		if !parameterRE.MatchString(p.Key) || keys[p.Key] || len(p.Label) > 60 {
			return fmt.Errorf("the parameter %q has no valid key, or it exists twice", p.Key)
		}
		keys[p.Key] = true
		i := slices.IndexFunc(containers, func(c workloads.Container) bool { return c.Name == p.Container })
		if i < 0 {
			return fmt.Errorf("the parameter %q names no container", p.Key)
		}
		if _, set := containers[i].Env[p.Env]; set {
			return fmt.Errorf("the parameter %q has a setting that is set elsewhere", p.Key)
		}
		containers[i].Env[p.Env] = "x"
		switch p.Type {
		case "string":
			if p.Pattern == "" || len(p.Pattern) > 200 || p.Min != nil || p.Max != nil {
				return fmt.Errorf("the parameter %q is text and needs a pattern, without min and max", p.Key)
			}
			if _, err := p.expression(); err != nil {
				return fmt.Errorf("the pattern of the parameter %q is not valid", p.Key)
			}
		case "integer":
			if p.Pattern != "" || p.Min == nil || p.Max == nil || *p.Min > *p.Max {
				return fmt.Errorf("the parameter %q is a number and needs min and max, without a pattern", p.Key)
			}
		default:
			return fmt.Errorf("the type of the parameter %q must be string or integer", p.Key)
		}
		if p.Default != nil {
			if _, err := p.answer(*p.Default); err != nil {
				return err
			}
		}
	}
	return checkTemplate(store.OwnTemplate{Name: b.Name, Description: b.Description, Containers: containers, Access: b.ways()})
}

// expression matches the whole value. RE2 cannot be made to run for long.
func (p blueprintParameter) expression() (*regexp.Regexp, error) {
	if _, err := regexp.Compile(p.Pattern); err != nil { // "a)(b" would only be valid inside ours
		return nil, err
	}
	return regexp.Compile(`\A(?:` + p.Pattern + `)\z`)
}

func (p blueprintParameter) answer(v string) (string, error) {
	if p.Type == "integer" {
		n, err := strconv.Atoi(v)
		if err != nil || n < *p.Min || n > *p.Max {
			return "", fmt.Errorf("the parameter %q must be a number from %d to %d", p.Key, *p.Min, *p.Max)
		}
		return strconv.Itoa(n), nil
	}
	re, err := p.expression()
	if err != nil || len(v) > 2000 || !re.MatchString(v) {
		return "", fmt.Errorf("the parameter %q must match %s", p.Key, p.Pattern)
	}
	return v, nil
}

// build makes the containers of one deployment.
func (b blueprintSpec) build(values map[string]string, resources resourceOverrides) ([]workloads.Container, error) {
	out := b.containers()
	find := func(name string) int {
		return slices.IndexFunc(out, func(c workloads.Container) bool { return c.Name == name })
	}
	for key := range values {
		if !slices.ContainsFunc(b.Parameters, func(p blueprintParameter) bool { return p.Key == key }) {
			return nil, fmt.Errorf("%q is not a parameter of this blueprint", key)
		}
	}
	for _, p := range b.Parameters {
		v, given := values[p.Key]
		if !given && p.Default != nil {
			v, given = *p.Default, true
		}
		if !given {
			if p.Required {
				return nil, fmt.Errorf("the parameter %q is missing", p.Key)
			}
			continue
		}
		v, err := p.answer(v)
		if err != nil {
			return nil, err
		}
		out[find(p.Container)].Env[p.Env] = v
	}
	for name, o := range resources {
		i := find(name)
		if i < 0 {
			return nil, fmt.Errorf("resources: there is no container %q", name)
		}
		if o.MemoryMB != nil {
			out[i].MemoryMB = *o.MemoryMB
		}
		if o.CPUs != nil {
			out[i].CPUs = *o.CPUs
		}
		if o.PIDs != nil {
			out[i].PIDs = *o.PIDs
		}
	}
	return out, nil
}

// onlyImagesDiffer reports whether b is another version of the same thing: then
// moving from one to the other needs no more than new images.
func (b blueprintSpec) onlyImagesDiffer(o blueprintSpec) bool {
	bare := func(s blueprintSpec) []byte {
		s.Name, s.Version, s.Description = "", "", ""
		s.Containers = slices.Clone(s.Containers)
		for i := range s.Containers {
			s.Containers[i].Image, s.Containers[i].Tag = repo(s.Containers[i].Image), ""
		}
		raw, _ := json.Marshal(s)
		return raw
	}
	return bytes.Equal(bare(b), bare(o))
}

// ---------- the Service API ----------

type blueprintView struct {
	ID        string          `json:"id"`
	Status    string          `json:"status"`
	Note      string          `json:"note,omitempty"`
	CreatedAt time.Time       `json:"created_at"`
	DecidedAt *time.Time      `json:"decided_at,omitempty"`
	Spec      json.RawMessage `json:"spec"`
}

func viewBlueprint(b store.ServiceBlueprint) blueprintView {
	return blueprintView{b.ID, b.Status, b.Note, b.CreatedAt, b.DecidedAt, b.Spec}
}

// blueprint loads one of the account, or answers for the caller.
func (s *Server) blueprint(w http.ResponseWriter, r *http.Request, id string) (b store.ServiceBlueprint, spec blueprintSpec, ok bool) {
	list, err := s.store.ListServiceBlueprints(r.Context(), serviceFrom(r).account.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to load the blueprints")
		return b, spec, false
	}
	i := slices.IndexFunc(list, func(o store.ServiceBlueprint) bool { return o.ID == id })
	if i < 0 {
		writeError(w, http.StatusNotFound, "not_found", "Blueprint not found")
		return b, spec, false
	}
	if json.Unmarshal(list[i].Spec, &spec) != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to read the blueprint")
		return b, spec, false
	}
	return list[i], spec, true
}

// approvedBlueprint is blueprint for what is to run.
func (s *Server) approvedBlueprint(w http.ResponseWriter, r *http.Request, id string) (store.ServiceBlueprint, blueprintSpec, bool) {
	b, spec, ok := s.blueprint(w, r, id)
	if ok && b.Status != model.BlueprintApproved {
		writeError(w, http.StatusConflict, "blueprint_not_approved", "This blueprint is "+b.Status+"; an administrator has to approve it")
		return b, spec, false
	}
	return b, spec, ok
}

// stillApproved keeps a service from starting what an administrator stopped
// trusting. Settings of an administrator need no blueprint.
func (s *Server) stillApproved(w http.ResponseWriter, r *http.Request, row store.WorkloadRow) bool {
	if row.BlueprintID == "" {
		return true
	}
	_, _, ok := s.approvedBlueprint(w, r, row.BlueprintID)
	return ok
}

func (s *Server) handleServiceBlueprints(w http.ResponseWriter, r *http.Request) {
	list, err := s.store.ListServiceBlueprints(r.Context(), serviceFrom(r).account.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to load the blueprints")
		return
	}
	if status := r.URL.Query().Get("status"); status != "" {
		list = slices.DeleteFunc(list, func(b store.ServiceBlueprint) bool { return b.Status != status })
	}
	page, next, ok := servicePage(w, r, list, func(b store.ServiceBlueprint) string { return fmt.Sprintf("%020d_%s", b.CreatedAt.UnixNano(), b.ID) }, true)
	if !ok {
		return
	}
	out := []blueprintView{}
	for _, b := range page {
		out = append(out, viewBlueprint(b))
	}
	writeJSON(w, http.StatusOK, map[string]any{"blueprints": out, "next_cursor": next})
}

func (s *Server) handleServiceBlueprint(w http.ResponseWriter, r *http.Request) {
	if b, _, ok := s.blueprint(w, r, r.PathValue("blueprint")); ok {
		writeJSON(w, http.StatusOK, map[string]any{"blueprint": viewBlueprint(b)})
	}
}

func (s *Server) handleProposeBlueprint(w http.ResponseWriter, r *http.Request) {
	var spec blueprintSpec
	if err := decodeJSON(r, &spec); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "Not a blueprint: "+err.Error())
		return
	}
	spec.normalize()
	if err := spec.check(); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	raw, err := json.Marshal(spec)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "Not a blueprint")
		return
	}
	c := serviceFrom(r)
	s.services.blueprints.Lock()
	defer s.services.blueprints.Unlock()
	list, err := s.store.ListServiceBlueprints(r.Context(), c.account.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to load the blueprints")
		return
	}
	pending := 0
	for _, o := range list {
		if o.Name == spec.Name && o.Version == spec.Version {
			if !bytes.Equal(o.Spec, raw) {
				writeError(w, http.StatusConflict, "already_exists", "This version exists with another specification. Choose a new version.")
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"blueprint": viewBlueprint(o)})
			return
		}
		if o.Status == model.BlueprintPending {
			pending++
		}
	}
	if pending >= maxPendingBlueprints || len(list) >= maxBlueprints {
		writeError(w, http.StatusConflict, "quota_exceeded", "Too many blueprints. Wait for a decision, or delete some.")
		return
	}
	b := store.ServiceBlueprint{ID: auth.GenerateID("bp"), AccountID: c.account.ID, Name: spec.Name, Version: spec.Version, Spec: raw, Status: model.BlueprintPending, CreatedAt: time.Now().UTC()}
	if err := s.store.CreateServiceBlueprint(r.Context(), b); err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to save the blueprint")
		return
	}
	s.auditSecurity(r, "", "service_blueprint.proposed", "service_blueprint", b.ID, map[string]any{"name": b.Name, "version": b.Version, "images": spec.images()})
	s.servicesChanged()
	s.send(r.Context(), notify.Message{Kind: model.NotifySecurity, Title: c.account.Name + " wants to run " + b.Name + " " + b.Version,
		Body: "It can only do that once you approve it under Settings.", URL: "/settings#services", Topic: "blueprint:" + c.account.ID})
	writeJSON(w, http.StatusCreated, map[string]any{"blueprint": viewBlueprint(b)})
}

func (s *Server) handleWithdrawBlueprint(w http.ResponseWriter, r *http.Request) {
	if !confirmed(w, r, "Deleting a blueprint") {
		return
	}
	b, _, ok := s.blueprint(w, r, r.PathValue("blueprint"))
	if !ok {
		return
	}
	s.workloads.change.Lock() // nobody may deploy it meanwhile
	defer s.workloads.change.Unlock()
	rows, err := s.store.ListServiceWorkloads(r.Context(), b.AccountID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to load the workloads")
		return
	}
	if slices.ContainsFunc(rows, func(o store.WorkloadRow) bool { return o.BlueprintID == b.ID || o.BlueprintBefore == b.ID }) {
		writeError(w, http.StatusConflict, "conflict", "A workload uses this blueprint")
		return
	}
	if err := s.store.DeleteServiceBlueprint(r.Context(), b.AccountID, b.ID); errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "not_found", "Blueprint not found")
		return
	} else if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to delete the blueprint")
		return
	}
	s.auditSecurity(r, "", "service_blueprint.deleted", "service_blueprint", b.ID, map[string]any{"name": b.Name, "version": b.Version})
	s.servicesChanged()
	w.WriteHeader(http.StatusNoContent)
}

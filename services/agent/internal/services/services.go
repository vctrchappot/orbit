// Package services probes well-known local services (read-only by default) and,
// only when the operator opted in with --allow-service-control, performs a
// small allowlisted set of lifecycle operations on them.
//
// Nothing here accepts shell strings: every operation maps to a fixed argv or
// a loopback HTTP call, and every target is re-validated against fresh state.
package services

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
)

const (
	StatusRunning      = "running"
	StatusStopped      = "stopped"
	StatusNotInstalled = "not_installed"
	StatusUnknown      = "unknown"
)

// Control verbs advertised per service.
const (
	CtlStart       = "start"
	CtlStop        = "stop"
	CtlRestart     = "restart"
	CtlUnloadModel = "unload_model"
)

// Action types understood by Execute (mirrors the control-plane registry).
const (
	ActionStart       = "service_start"
	ActionStop        = "service_stop"
	ActionRestart     = "service_restart"
	ActionModelUnload = "model_unload"
)

var ActionTypes = []string{ActionStart, ActionStop, ActionRestart, ActionModelUnload}

const msgControlDisabled = "Service control is disabled on this agent (enable with --allow-service-control)"

type Service struct {
	ID          string        `json:"id"`
	Name        string        `json:"name"`
	Status      string        `json:"status"`
	Version     string        `json:"version,omitempty"`
	Detail      string        `json:"detail,omitempty"`
	Endpoint    string        `json:"endpoint,omitempty"`
	Manager     string        `json:"manager,omitempty"`
	Controls    []string      `json:"controls,omitempty"`
	ControlNote string        `json:"control_note,omitempty"`
	Models      []OllamaModel `json:"models,omitempty"`
	Containers  []Container   `json:"containers,omitempty"`
	Apps        []AppState    `json:"apps,omitempty"`
	Units       []Unit        `json:"units,omitempty"`
	CheckedAt   time.Time     `json:"checked_at"`
}

type OllamaModel struct {
	Name      string `json:"name"`
	SizeBytes int64  `json:"size_bytes,omitempty"`
	VRAMBytes int64  `json:"vram_bytes,omitempty"`
	ExpiresAt string `json:"expires_at,omitempty"`
}

type Container struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Image  string `json:"image"`
	State  string `json:"state"`
	Status string `json:"status"`
}

type Params struct {
	Service string `json:"service"`
	Target  string `json:"target,omitempty"`
}

// ---------- Prober ----------

type Prober struct {
	allowControl bool
	apps         []App
	ttl          time.Duration
	ollamaAddr   string
	sshAddr      string
	sunshineAddr string
	servers      []server
	seenServers  sync.Map     // ids that answered since the agent started
	recognise    func() []App // programs known without registration
	seen         seenUnits
	units        func(context.Context) ([]Unit, map[string][]Port, bool)
	pages        webPages

	mu     sync.Mutex
	cache  []Service
	cached time.Time
	// opMu serializes lifecycle operations so two requests can't race.
	opMu sync.Mutex
}

func NewProber(allowControl bool) *Prober {
	return &Prober{
		allowControl: allowControl,
		ttl:          30 * time.Second,
		ollamaAddr:   OllamaAddr(os.Getenv("OLLAMA_HOST")),
		sshAddr:      "127.0.0.1:22",
		sunshineAddr: "127.0.0.1:47990",
		servers:      servers,
		recognise:    installedApps,
		units:        systemUnitsNow,
	}
}

func (p *Prober) ControlEnabled() bool { return p.allowControl }

// SetApps supplies the locally registered applications.
func (p *Prober) SetApps(apps []App) { p.apps = apps }

// Snapshot returns cached probe results, refreshing them when older than the
// TTL or when force is set.
func (p *Prober) Snapshot(ctx context.Context, force bool) []Service {
	p.mu.Lock()
	if !force && p.cache != nil && time.Since(p.cached) < p.ttl {
		out := slices.Clone(p.cache)
		p.mu.Unlock()
		return out
	}
	p.mu.Unlock()

	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	probes := []func(context.Context) Service{p.probeOllama, p.probeDocker, p.probeSSH, p.probeSunshine}
	if len(p.allApps()) > 0 {
		probes = append(probes, p.probeApps)
	}
	results := make([]Service, len(probes))
	var wg sync.WaitGroup
	for i, fn := range probes {
		wg.Add(1)
		go func(i int, fn func(context.Context) Service) {
			defer wg.Done()
			s := fn(ctx)
			s.CheckedAt = time.Now().UTC()
			results[i] = s
		}(i, fn)
	}
	others := p.probeServers(ctx)
	wg.Wait()
	results = append(results, others...)
	if s, ok := p.probeUnits(ctx, results); ok {
		results = append(results, s)
	}

	p.mu.Lock()
	p.cache, p.cached = results, time.Now()
	p.mu.Unlock()
	return slices.Clone(results)
}

func (p *Prober) invalidate() {
	p.mu.Lock()
	p.cache = nil
	p.mu.Unlock()
}

// ---------- validation ----------

var (
	containerIDRe = regexp.MustCompile(`^[a-f0-9]{12,64}$`)
	modelNameRe   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/@+-]{0,199}$`)
)

// ValidateParams enforces the allowlisted (action, service, target) shapes.
// The control plane applies the same rules before dispatching.
func ValidateParams(actionType string, p Params) error {
	switch actionType {
	case ActionStart, ActionStop, ActionRestart:
		switch p.Service {
		case "ollama":
			if p.Target != "" {
				return errors.New("ollama lifecycle actions take no target")
			}
		case "docker":
			if !containerIDRe.MatchString(p.Target) {
				return errors.New("docker actions require a container ID (12–64 lowercase hex characters)")
			}
		case "app":
			if !appIDRe.MatchString(p.Target) {
				return errors.New("application actions require a registered application id")
			}
		case "process":
			pid, name, ok := strings.Cut(p.Target, ":")
			if actionType != ActionStop || !ok || name == "" || len(name) > 200 || pid == "" || strings.Trim(pid, "0123456789") != "" {
				return errors.New("processes can only be stopped, given as pid:name")
			}
		default:
			return fmt.Errorf("service %q does not support lifecycle control", p.Service)
		}
	case ActionModelUnload:
		if p.Service != "ollama" {
			return errors.New("model_unload is only supported for ollama")
		}
		if !modelNameRe.MatchString(p.Target) {
			return errors.New("invalid model name")
		}
	default:
		return fmt.Errorf("action %q is not a service action", actionType)
	}
	return nil
}

func IsServiceAction(actionType string) bool { return slices.Contains(ActionTypes, actionType) }

// Execute performs one allowlisted service operation and reports the observed
// outcome. "succeeded" means the post-condition was verified (e.g. Ollama
// actually answers after a start), not merely that a command exited 0.
func (p *Prober) Execute(ctx context.Context, actionType string, params Params) (status, message string) {
	if !p.allowControl {
		return "unsupported", msgControlDisabled
	}
	if err := ValidateParams(actionType, params); err != nil {
		return "failed", err.Error()
	}
	p.opMu.Lock()
	defer p.opMu.Unlock()
	defer p.invalidate()

	switch params.Service {
	case "ollama":
		if actionType == ActionModelUnload {
			return p.ollamaUnload(ctx, params.Target)
		}
		return p.ollamaLifecycle(ctx, actionType)
	case "app":
		return p.appLifecycle(ctx, actionType, params.Target)
	case "process":
		return stopProcess(ctx, params.Target)
	case "docker":
		return p.dockerLifecycle(ctx, actionType, params.Target)
	}
	return "unsupported", "Unknown service"
}

// ---------- shared helpers ----------

// OllamaAddr maps OLLAMA_HOST to a loopback address, keeping only its port.
// The agent never talks to a non-local Ollama.
func OllamaAddr(env string) string {
	port := "11434"
	env = strings.TrimSpace(env)
	env = strings.TrimPrefix(strings.TrimPrefix(env, "http://"), "https://")
	env = strings.TrimRight(env, "/")
	if env != "" {
		if _, pt, err := net.SplitHostPort(env); err == nil && pt != "" {
			port = pt
		} else if !strings.Contains(env, ":") && strings.Trim(env, "0123456789") == "" {
			port = env
		}
	}
	return net.JoinHostPort("127.0.0.1", port)
}

func tcpOpen(ctx context.Context, addr string, timeout time.Duration) bool {
	d := net.Dialer{Timeout: timeout}
	c, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return false
	}
	_ = c.Close()
	return true
}

// waitFor polls cond until it returns want or the deadline passes.
func waitFor(ctx context.Context, timeout time.Duration, want bool, cond func(context.Context) bool) bool {
	deadline := time.Now().Add(timeout)
	for {
		if cond(ctx) == want {
			return true
		}
		if time.Now().After(deadline) || ctx.Err() != nil {
			return false
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(500 * time.Millisecond):
		}
	}
}

func fileExists(p string) bool {
	if p == "" {
		return false
	}
	st, err := os.Stat(p)
	return err == nil && !st.IsDir()
}

func dirExists(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.IsDir()
}

func verb(actionType string) string {
	switch actionType {
	case ActionStart:
		return CtlStart
	case ActionStop:
		return CtlStop
	case ActionRestart:
		return CtlRestart
	}
	return ""
}

// ParseBrewServiceRunning reads `brew services info <name> --json` output.
func ParseBrewServiceRunning(out string) (running, known bool) {
	var rows []struct {
		Running *bool `json:"running"`
	}
	if err := json.Unmarshal([]byte(out), &rows); err != nil || len(rows) == 0 || rows[0].Running == nil {
		return false, false
	}
	return *rows[0].Running, true
}

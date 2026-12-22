package services

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

var httpClient = &http.Client{Timeout: 3 * time.Second}

func (p *Prober) ollamaGet(ctx context.Context, path string, v any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+p.ollamaAddr+path, nil)
	if err != nil {
		return err
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return &httpStatusError{resp.StatusCode}
	}
	return json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(v)
}

type httpStatusError struct{ code int }

func (e *httpStatusError) Error() string { return "HTTP " + http.StatusText(e.code) }

func (p *Prober) ollamaUp(ctx context.Context) bool {
	var v struct {
		Version string `json:"version"`
	}
	return p.ollamaGet(ctx, "/api/version", &v) == nil
}

// ParseOllamaPS converts /api/ps output into loaded models.
func ParseOllamaPS(raw []byte) ([]OllamaModel, error) {
	var ps struct {
		Models []struct {
			Name      string `json:"name"`
			Model     string `json:"model"`
			Size      int64  `json:"size"`
			SizeVRAM  int64  `json:"size_vram"`
			ExpiresAt string `json:"expires_at"`
		} `json:"models"`
	}
	if err := json.Unmarshal(raw, &ps); err != nil {
		return nil, err
	}
	out := []OllamaModel{}
	for _, m := range ps.Models {
		name := m.Name
		if name == "" {
			name = m.Model
		}
		if name == "" {
			continue
		}
		out = append(out, OllamaModel{Name: name, SizeBytes: m.Size, VRAMBytes: m.SizeVRAM, ExpiresAt: m.ExpiresAt})
	}
	return out, nil
}

func (p *Prober) ollamaModels(ctx context.Context) ([]OllamaModel, error) {
	var raw json.RawMessage
	if err := p.ollamaGet(ctx, "/api/ps", &raw); err != nil {
		return nil, err
	}
	return ParseOllamaPS(raw)
}

func (p *Prober) probeOllama(ctx context.Context) Service {
	s := Service{ID: "ollama", Name: "Ollama", Endpoint: p.ollamaAddr}
	mgr, note := ollamaManager(ctx)
	s.Manager = mgr
	var v struct {
		Version string `json:"version"`
	}
	if err := p.ollamaGet(ctx, "/api/version", &v); err == nil {
		s.Status = StatusRunning
		s.Version = v.Version
		if models, err := p.ollamaModels(ctx); err == nil {
			s.Models = models
			if len(models) == 0 {
				s.Detail = "No models loaded"
			} else {
				s.Detail = plural(len(models), "model") + " loaded"
			}
		}
	} else if ollamaInstalled() || mgr != "" {
		s.Status = StatusStopped
		s.Detail = "Installed but not answering on " + p.ollamaAddr
	} else {
		s.Status = StatusNotInstalled
	}

	if s.Status == StatusNotInstalled {
		return s
	}
	switch {
	case !p.allowControl:
		s.ControlNote = "Read-only. Start the agent with --allow-service-control to manage Ollama."
	case mgr == "":
		s.Controls = []string{CtlUnloadModel}
		s.ControlNote = note
	case s.Status == StatusRunning && !managedRunning(ctx, mgr):
		// Something else (e.g. `ollama serve` in a terminal) owns the running
		// instance; stopping "the service" would not touch it.
		s.Controls = []string{CtlUnloadModel}
		s.ControlNote = unmanagedNote(mgr)
	default:
		s.Controls = []string{CtlStart, CtlStop, CtlRestart, CtlUnloadModel}
		s.ControlNote = note
	}
	return s
}

func (p *Prober) ollamaLifecycle(ctx context.Context, actionType string) (string, string) {
	mgr, note := ollamaManager(ctx)
	if mgr == "" {
		if note == "" {
			note = "No supported per-user way to manage Ollama was found on this device."
		}
		return "unsupported", note
	}
	op := verb(actionType)
	if op != CtlStart && p.ollamaUp(ctx) && !managedRunning(ctx, mgr) {
		return "unsupported", unmanagedNote(mgr)
	}
	if op == CtlStart && p.ollamaUp(ctx) {
		return "succeeded", "Ollama is already answering on " + p.ollamaAddr
	}
	if err := ollamaControl(ctx, mgr, op); err != nil {
		return "failed", "Ollama " + op + " failed: " + err.Error()
	}
	switch op {
	case CtlStop:
		if waitFor(ctx, 15*time.Second, false, p.ollamaUp) {
			return "succeeded", "Ollama stopped (no longer answering on " + p.ollamaAddr + ")"
		}
		return "failed", "Stop was requested but Ollama is still answering after 15s"
	default:
		if waitFor(ctx, 25*time.Second, true, p.ollamaUp) {
			return "succeeded", "Ollama is answering on " + p.ollamaAddr
		}
		return "failed", strings.ToUpper(op[:1]) + op[1:] + " was requested but Ollama did not answer within 25s"
	}
}

func (p *Prober) ollamaUnload(ctx context.Context, model string) (string, string) {
	models, err := p.ollamaModels(ctx)
	if err != nil {
		return "failed", "Ollama is not reachable: " + err.Error()
	}
	found := false
	for _, m := range models {
		if m.Name == model {
			found = true
			break
		}
	}
	if !found {
		return "failed", "Model '" + model + "' is not currently loaded"
	}
	body, _ := json.Marshal(map[string]any{"model": model, "keep_alive": 0})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+p.ollamaAddr+"/api/generate", bytes.NewReader(body))
	if err != nil {
		return "failed", err.Error()
	}
	req.Header.Set("Content-Type", "application/json")
	c := &http.Client{Timeout: 30 * time.Second}
	resp, err := c.Do(req)
	if err != nil {
		return "failed", "Unload request failed: " + err.Error()
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "failed", "Ollama rejected the unload request (HTTP " + http.StatusText(resp.StatusCode) + ")"
	}
	gone := waitFor(ctx, 10*time.Second, true, func(c context.Context) bool {
		ms, err := p.ollamaModels(c)
		if err != nil {
			return false
		}
		for _, m := range ms {
			if m.Name == model {
				return false
			}
		}
		return true
	})
	if !gone {
		return "failed", "Unload was requested but '" + model + "' is still loaded after 10s"
	}
	return "succeeded", "Unloaded " + model + " from memory"
}

func plural(n int, word string) string {
	if n == 1 {
		return "1 " + word
	}
	return strconv.Itoa(n) + " " + word + "s"
}

// managedRunning reports whether the manager's own instance is running. When
// the state can't be determined it returns true, so controls stay available
// and the post-condition check still guards the result.
func managedRunning(ctx context.Context, mgr string) bool {
	running, known := ollamaManagedRunning(ctx, mgr)
	return running || !known
}

func unmanagedNote(mgr string) string {
	via := map[string]string{"brew": "brew services", "app": "the Ollama app", "systemd-user": "its systemd user unit"}[mgr]
	if via == "" {
		via = "its service manager"
	}
	return "Ollama is running outside " + via + " (for example `ollama serve` in a terminal), so it can't be stopped or restarted from here. Model unloading still works."
}

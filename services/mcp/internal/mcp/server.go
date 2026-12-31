package mcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"runtime"
	"strings"
	"time"
)

const (
	ServerName      = "compute-hub-mcp"
	ServerVersion   = "0.6.0"
	ProtocolVersion = "2024-11-05"
)

type Config struct {
	ServerURL      string
	Token          string
	AllowMutations bool
	HTTPClient     *http.Client
}

type Server struct {
	cfg    Config
	client *http.Client
	logger *slog.Logger
}

func NewServer(cfg Config, logger *slog.Logger) *Server {
	cfg.ServerURL = strings.TrimRight(strings.TrimSpace(cfg.ServerURL), "/")
	hc := cfg.HTTPClient
	if hc == nil {
		hc = &http.Client{Timeout: 20 * time.Second}
	}
	if logger == nil {
		logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	return &Server{cfg: cfg, client: hc, logger: logger}
}

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type toolDef struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema"`
}

// ServeStdio reads newline-delimited JSON-RPC 2.0 MCP messages from r and writes responses to w.
func (s *Server) ServeStdio(ctx context.Context, r io.Reader, w io.Writer) error {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 0, 64<<10), 2<<20)
	enc := json.NewEncoder(w)

	for scanner.Scan() {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		line := bytes.TrimSpace(scanner.Bytes())
		if len(line) == 0 {
			continue
		}
		var req rpcRequest
		if err := json.Unmarshal(line, &req); err != nil {
			_ = enc.Encode(rpcResponse{
				JSONRPC: "2.0",
				Error:   &rpcError{Code: -32700, Message: "parse error"},
			})
			continue
		}
		resp := s.HandleRequest(ctx, req)
		if resp != nil {
			if err := enc.Encode(resp); err != nil {
				return err
			}
		}
	}
	return scanner.Err()
}

func (s *Server) HandleRequest(ctx context.Context, req rpcRequest) *rpcResponse {
	// Notifications have no ID and receive no response.
	isNotification := len(bytes.TrimSpace(req.ID)) == 0 || string(bytes.TrimSpace(req.ID)) == "null"

	switch req.Method {
	case "initialize":
		return &rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]any{
				"protocolVersion": ProtocolVersion,
				"capabilities": map[string]any{
					"tools": map[string]any{"listChanged": false},
				},
				"serverInfo": map[string]any{
					"name":    ServerName,
					"version": ServerVersion,
				},
			},
		}

	case "notifications/initialized":
		return nil

	case "ping":
		return &rpcResponse{JSONRPC: "2.0", ID: req.ID, Result: map[string]any{}}

	case "tools/list":
		return &rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result:  map[string]any{"tools": s.tools()},
		}

	case "tools/call":
		var p struct {
			Name      string         `json:"name"`
			Arguments map[string]any `json:"arguments"`
		}
		if err := json.Unmarshal(req.Params, &p); err != nil {
			return &rpcResponse{
				JSONRPC: "2.0",
				ID:      req.ID,
				Error:   &rpcError{Code: -32602, Message: "invalid tools/call params"},
			}
		}
		text, isErr := s.callTool(ctx, p.Name, p.Arguments)
		return &rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]any{
				"content": []map[string]any{
					{"type": "text", "text": text},
				},
				"isError": isErr,
			},
		}

	default:
		if isNotification {
			return nil
		}
		return &rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Error:   &rpcError{Code: -32601, Message: "method not found: " + req.Method},
		}
	}
}

func (s *Server) tools() []toolDef {
	readTools := []toolDef{
		{
			Name:        "list_devices",
			Description: "List all registered Orbit devices, their real connectivity status, hardware specs, and demo flags.",
			InputSchema: map[string]any{"type": "object", "properties": map[string]any{}},
		},
		{
			Name:        "get_diagnostics",
			Description: "List what currently needs attention across the fleet: offline devices, failed actions, full disks, stopped watched services, pending updates.",
			InputSchema: map[string]any{"type": "object", "properties": map[string]any{}},
		},
		{
			Name:        "get_device",
			Description: "Get full details for one device including live CPU/RAM/GPU metrics, service probes (apps, Docker, SSH, media servers, databases and more), and recent wake/action history.",
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"device_id"},
				"properties": map[string]any{
					"device_id": map[string]any{"type": "string", "description": "Device ID (e.g. dev_...)"},
				},
			},
		},
		{
			Name:        "get_device_metrics",
			Description: "Fetch downsampled historical CPU, memory, and GPU telemetry for a device.",
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"device_id"},
				"properties": map[string]any{
					"device_id": map[string]any{"type": "string"},
					"range":     map[string]any{"type": "string", "enum": []string{"1h", "6h", "24h", "7d"}},
				},
			},
		},
		{
			Name:        "get_energy",
			Description: "Energy use, power draw and cost of one device, or of all devices together without device_id. wh is watt-hours; estimated_wh is the calculated part of it. parts_wh covers processor and graphics only and is less than the device uses. Buckets with 0 seconds have no values, which does not mean zero use.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"device_id": map[string]any{"type": "string"},
					"per":       map[string]any{"type": "string", "enum": []string{"hour", "day", "week", "month"}},
				},
			},
		},
		{
			Name:        "probe_device",
			Description: "Run a secondary private Tailscale/LAN reachability probe (TCP/ICMP) on a real device without modifying its agent online status.",
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"device_id"},
				"properties": map[string]any{
					"device_id": map[string]any{"type": "string"},
				},
			},
		},
		{
			Name:        "list_workflows",
			Description: "List declarative automation workflows, their allowlisted steps, risk/confirmation requirements, and schedules.",
			InputSchema: map[string]any{"type": "object", "properties": map[string]any{}},
		},
		{
			Name:        "list_jobs",
			Description: "List recent persistent workflow jobs and their execution states.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"limit": map[string]any{"type": "integer", "minimum": 1, "maximum": 100},
				},
			},
		},
		{
			Name:        "get_job",
			Description: "Get detailed step progress and streamed logs for a persistent job.",
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"job_id"},
				"properties": map[string]any{
					"job_id": map[string]any{"type": "string"},
				},
			},
		},
		{
			Name:        "list_audit_logs",
			Description: "Query recent append-only security audit log entries.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"device_id": map[string]any{"type": "string"},
					"action":    map[string]any{"type": "string"},
					"limit":     map[string]any{"type": "integer", "minimum": 1, "maximum": 200},
				},
			},
		},
	}

	if !s.cfg.AllowMutations {
		return readTools
	}

	mutatingTools := []toolDef{
		{
			Name:        "wake_device",
			Description: "Send an IEEE 802.3 Wake-on-LAN UDP magic packet to a registered real device. Requires write:wake token scope. Does not confirm the device woke until its agent reconnects.",
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"device_id"},
				"properties": map[string]any{
					"device_id": map[string]any{"type": "string"},
				},
			},
		},
		{
			Name:        "run_device_action",
			Description: "Execute an allowlisted predefined action (no arbitrary shell). Requires write:actions token scope. Destructive or service-interrupting actions require explicit human confirmation (confirm=true).",
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"device_id", "action_type"},
				"properties": map[string]any{
					"device_id": map[string]any{"type": "string"},
					"action_type": map[string]any{
						"type": "string",
						"enum": []string{"ping_agent", "refresh_metrics", "lock_screen", "wake_screen", "sleep", "restart", "shutdown", "service_start", "service_stop", "service_restart", "model_unload"},
					},
					"confirm": map[string]any{"type": "boolean", "description": "Must be true after explicit human approval for sleep/restart/shutdown/service_stop/service_restart/model_unload."},
					"service": map[string]any{"type": "string", "enum": []string{"ollama", "docker"}},
					"target":  map[string]any{"type": "string", "description": "Container ID or Ollama model name when applicable."},
				},
			},
		},
		{
			Name:        "run_workflow",
			Description: "Trigger a saved declarative workflow as a persistent job. Requires write:workflows token scope. Destructive workflows require confirm=true after explicit human approval.",
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"workflow_id"},
				"properties": map[string]any{
					"workflow_id": map[string]any{"type": "string"},
					"confirm":     map[string]any{"type": "boolean"},
				},
			},
		},
	}

	return append(readTools, mutatingTools...)
}

func (s *Server) callTool(ctx context.Context, name string, args map[string]any) (string, bool) {
	str := func(k string) string {
		if v, ok := args[k].(string); ok {
			return strings.TrimSpace(v)
		}
		return ""
	}
	boolVal := func(k string) bool {
		if v, ok := args[k].(bool); ok {
			return v
		}
		return false
	}
	intVal := func(k string) int {
		if v, ok := args[k].(float64); ok {
			return int(v)
		}
		return 0
	}

	switch name {
	case "list_devices":
		return s.doAPI(ctx, http.MethodGet, "/api/v1/devices", nil)

	case "get_diagnostics":
		return s.doAPI(ctx, http.MethodGet, "/api/v1/diagnostics", nil)

	case "get_device":
		id := str("device_id")
		if id == "" {
			return "device_id is required", true
		}
		return s.doAPI(ctx, http.MethodGet, "/api/v1/devices/"+url.PathEscape(id), nil)

	case "get_device_metrics":
		id := str("device_id")
		if id == "" {
			return "device_id is required", true
		}
		rng := str("range")
		if rng == "" {
			rng = "1h"
		}
		return s.doAPI(ctx, http.MethodGet, "/api/v1/devices/"+url.PathEscape(id)+"/metrics?range="+url.QueryEscape(rng), nil)

	case "get_energy":
		per := str("per")
		if per == "" {
			per = "day"
		}
		path := "/api/v1/energy"
		if id := str("device_id"); id != "" {
			path = "/api/v1/devices/" + url.PathEscape(id) + "/energy"
		}
		return s.doAPI(ctx, http.MethodGet, path+"?per="+url.QueryEscape(per), nil)

	case "probe_device":
		id := str("device_id")
		if id == "" {
			return "device_id is required", true
		}
		return s.doAPI(ctx, http.MethodPost, "/api/v1/devices/"+url.PathEscape(id)+"/probe", map[string]any{})

	case "list_workflows":
		return s.doAPI(ctx, http.MethodGet, "/api/v1/workflows", nil)

	case "list_jobs":
		limit := intVal("limit")
		path := "/api/v1/jobs"
		if limit > 0 {
			path += fmt.Sprintf("?limit=%d", limit)
		}
		return s.doAPI(ctx, http.MethodGet, path, nil)

	case "get_job":
		id := str("job_id")
		if id == "" {
			return "job_id is required", true
		}
		return s.doAPI(ctx, http.MethodGet, "/api/v1/jobs/"+url.PathEscape(id), nil)

	case "list_audit_logs":
		qs := url.Values{}
		if d := str("device_id"); d != "" {
			qs.Set("device_id", d)
		}
		if a := str("action"); a != "" {
			qs.Set("action", a)
		}
		if l := intVal("limit"); l > 0 {
			qs.Set("limit", fmt.Sprintf("%d", l))
		}
		path := "/api/v1/audit-logs"
		if encoded := qs.Encode(); encoded != "" {
			path += "?" + encoded
		}
		return s.doAPI(ctx, http.MethodGet, path, nil)

	case "wake_device":
		if !s.cfg.AllowMutations {
			return "mutating tools are disabled (start compute-hub-mcp with --allow-mutations)", true
		}
		id := str("device_id")
		if id == "" {
			return "device_id is required", true
		}
		return s.doAPI(ctx, http.MethodPost, "/api/v1/devices/"+url.PathEscape(id)+"/wake", map[string]any{})

	case "run_device_action":
		if !s.cfg.AllowMutations {
			return "mutating tools are disabled (start compute-hub-mcp with --allow-mutations)", true
		}
		id := str("device_id")
		act := str("action_type")
		if id == "" || act == "" {
			return "device_id and action_type are required", true
		}
		body := map[string]any{
			"action_type": act,
			"confirm":     boolVal("confirm"),
		}
		if svc := str("service"); svc != "" {
			body["params"] = map[string]any{
				"service": svc,
				"target":  str("target"),
			}
		}
		return s.doAPI(ctx, http.MethodPost, "/api/v1/devices/"+url.PathEscape(id)+"/actions", body)

	case "run_workflow":
		if !s.cfg.AllowMutations {
			return "mutating tools are disabled (start compute-hub-mcp with --allow-mutations)", true
		}
		id := str("workflow_id")
		if id == "" {
			return "workflow_id is required", true
		}
		return s.doAPI(ctx, http.MethodPost, "/api/v1/workflows/"+url.PathEscape(id)+"/run", map[string]any{
			"confirm": boolVal("confirm"),
		})

	default:
		return "unknown tool: " + name, true
	}
}

func (s *Server) doAPI(ctx context.Context, method, path string, body any) (string, bool) {
	if s.cfg.ServerURL == "" || s.cfg.Token == "" {
		return "COMPUTE_HUB_URL and COMPUTE_HUB_MCP_TOKEN must be configured", true
	}
	var reader io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err.Error(), true
		}
		reader = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, s.cfg.ServerURL+path, reader)
	if err != nil {
		return err.Error(), true
	}
	req.Header.Set("Authorization", "Bearer "+s.cfg.Token)
	req.Header.Set("X-Compute-Hub-Client", "mcp")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	resp, err := s.client.Do(req)
	if err != nil {
		return fmt.Sprintf("control plane request failed: %v", err), true
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return err.Error(), true
	}
	var pretty bytes.Buffer
	if json.Indent(&pretty, raw, "", "  ") == nil {
		raw = pretty.Bytes()
	}
	if resp.StatusCode >= 400 {
		return fmt.Sprintf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(raw))), true
	}
	return string(raw), false
}

// safeServer refuses to send the token in the clear. Inside a tailnet, plain
// http is encrypted by Tailscale.
func safeServer(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") {
		return errors.New("COMPUTE_HUB_URL must look like https://host.example.ts.net")
	}
	if u.Scheme == "https" || u.Hostname() == "localhost" || strings.HasSuffix(u.Hostname(), ".ts.net") {
		return nil
	}
	ip, err := netip.ParseAddr(u.Hostname())
	if err == nil && (ip.IsLoopback() || netip.MustParsePrefix("100.64.0.0/10").Contains(ip) || netip.MustParsePrefix("fd7a:115c:a1e0::/48").Contains(ip)) {
		return nil
	}
	return errors.New("use https: plain http is only allowed for this computer and inside your tailnet")
}

// ReadTokenFile reads a token that only its owner can read.
func ReadTokenFile(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return "", err
	}
	// Windows has access lists instead of these modes.
	if runtime.GOOS != "windows" && info.Mode().Perm()&0o077 != 0 {
		return "", fmt.Errorf("other accounts can read %s; run: chmod 600 %s", path, path)
	}
	raw, err := io.ReadAll(io.LimitReader(f, 4096))
	return strings.TrimSpace(string(raw)), err
}

// ValidateConfig checks basic configuration invariants before serving.
func ValidateConfig(cfg Config) error {
	if strings.TrimSpace(cfg.ServerURL) == "" {
		return errors.New("COMPUTE_HUB_URL is required")
	}
	if err := safeServer(strings.TrimSpace(cfg.ServerURL)); err != nil {
		return err
	}
	if strings.TrimSpace(cfg.Token) == "" {
		return errors.New("COMPUTE_HUB_MCP_TOKEN (or COMPUTE_HUB_MCP_TOKEN_FILE) is required")
	}
	if !strings.HasPrefix(strings.TrimSpace(cfg.Token), "chm_") {
		return errors.New("API token must be a scoped Orbit token starting with chm_")
	}
	return nil
}

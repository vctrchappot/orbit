package extensions

import "context"

// ModuleStatus advertises live vs planned extension boundaries to the dashboard.
type ModuleStatus struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Status      string `json:"status"` // "active" | "planned"
	TargetPhase string `json:"target_phase"`
	Summary     string `json:"summary"`
}

// ServiceAdapter manages known local/LAN services (e.g., Ollama, Docker, SSHD, Sunshine).
type ServiceAdapter interface {
	ID() string
	ListServices(ctx context.Context, deviceID string) ([]ServiceInfo, error)
}

type ServiceInfo struct {
	Name   string `json:"name"`
	Status string `json:"status"`
}

// TerminalProvider brokers audited, short-lived interactive SSH sessions over Tailscale.
type TerminalProvider interface {
	OpenSession(ctx context.Context, deviceID, userID string) (sessionID string, err error)
}

// FileTransferProvider provides scoped, allowlisted SFTP browsing and transfer.
type FileTransferProvider interface {
	ListDirectory(ctx context.Context, deviceID, path string) ([]FileEntry, error)
}

type FileEntry struct {
	Name  string `json:"name"`
	Path  string `json:"path"`
	IsDir bool   `json:"is_dir"`
	Size  int64  `json:"size"`
}

// RemoteDesktopProvider generates secure remote desktop connection hints (RDP/VNC/Moonlight).
type RemoteDesktopProvider interface {
	ConnectionHint(ctx context.Context, deviceID string) (uri string, err error)
}

// WorkflowEngine runs declarative multi-step automation workflows.
type WorkflowEngine interface {
	Trigger(ctx context.Context, workflowID, actorID string) (runID string, err error)
}

// MCPBridge exposes scoped Compute Hub operations to the future services/mcp server.
type MCPBridge interface {
	Descriptor() ModuleStatus
}

// Modules returns the honest implementation state of every Compute Hub subsystem.
func Modules() []ModuleStatus {
	return []ModuleStatus{
		{
			ID:          "device_registry",
			Name:        "Device Registry & Live Status",
			Status:      "active",
			TargetPhase: "v0.1",
			Summary:     "Persistent SQLite registry, authenticated enrollment, live WebSocket heartbeats, and real macOS metrics.",
		},
		{
			ID:          "wake_on_lan",
			Name:        "Wake-on-LAN",
			Status:      "active",
			TargetPhase: "v0.1",
			Summary:     "IEEE 802.3 UDP magic packet dispatch with honest reconnection tracking.",
		},
		{
			ID:          "device_actions",
			Name:        "Predefined Device Actions",
			Status:      "active",
			TargetPhase: "v0.1",
			Summary:     "Allowlisted, audited actions with RBAC and opt-in power controls.",
		},
		{
			ID:          "gpu_telemetry",
			Name:        "GPU Telemetry & History",
			Status:      "active",
			TargetPhase: "v0.3",
			Summary:     "Per-adapter GPU load, memory and temperature (ioreg, nvidia-smi, amdgpu sysfs) with 1h–7d downsampled history and retention.",
		},
		{
			ID:          "services",
			Name:        "Service Adapters",
			Status:      "active",
			TargetPhase: "v0.3",
			Summary:     "Live Ollama, Docker, SSH and Sunshine status; opt-in Ollama and container start/stop/restart and model unloading.",
		},
		{
			ID:          "sessions",
			Name:        "Terminal & Remote Desktop Sessions",
			Status:      "active",
			TargetPhase: "v0.4",
			Summary:     "Short-lived audited SSH sessions over Tailscale/LAN with key-based auth, idle/max timeouts, and native VNC/RDP/Moonlight launchers.",
		},
		{
			ID:          "files",
			Name:        "Scoped File Browser",
			Status:      "active",
			TargetPhase: "v0.4",
			Summary:     "Root-allowlisted file browsing, text preview, SHA-256 verified downloads, and opt-in uploads without weakening host permissions.",
		},
		{
			ID:          "workflows",
			Name:        "Workflow Orchestration",
			Status:      "active",
			TargetPhase: "v0.5",
			Summary:     "Declarative multi-step automation across wake, online checks, allowlisted device/service actions, safe schedules, and notifications.",
		},
		{
			ID:          "jobs",
			Name:        "Job Queue",
			Status:      "active",
			TargetPhase: "v0.5",
			Summary:     "Persistent job queue with step progress, live log streaming, cancellation, and full audit trails.",
		},
		{
			ID:          "mcp",
			Name:        "MCP Server",
			Status:      "active",
			TargetPhase: "v0.6",
			Summary:     "Read-first stdio MCP server in services/mcp using scoped, revocable API tokens, confirmation gates, and full MCP audit logging.",
		},
	}
}

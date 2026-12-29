package model

import (
	"encoding/json"
	"time"
)

type Role string

const (
	RoleAdmin    Role = "admin"
	RoleOperator Role = "operator"
	RoleViewer   Role = "viewer"
)

func (r Role) Level() int {
	switch r {
	case RoleAdmin:
		return 3
	case RoleOperator:
		return 2
	case RoleViewer:
		return 1
	default:
		return 0
	}
}

func (r Role) Allows(minRole Role) bool {
	return r.Level() >= minRole.Level()
}

type User struct {
	ID          string     `json:"id"`
	Email       string     `json:"email"`
	Name        string     `json:"name"`
	Role        Role       `json:"role"`
	CreatedAt   time.Time  `json:"created_at"`
	UpdatedAt   time.Time  `json:"updated_at"`
	LastLoginAt *time.Time `json:"last_login_at,omitempty"`
	Disabled    bool       `json:"disabled,omitempty"`
}

type DeviceStatus string

const (
	StatusOnline   DeviceStatus = "online"
	StatusOffline  DeviceStatus = "offline"
	StatusSleeping DeviceStatus = "sleeping"
	StatusWaking   DeviceStatus = "waking"
	StatusUnknown  DeviceStatus = "unknown"
)

type WolSupport string

const (
	WolSupported   WolSupport = "supported"
	WolLimited     WolSupport = "limited"
	WolUnsupported WolSupport = "unsupported"
	WolUnknown     WolSupport = "unknown"
)

type FileRootCapability struct {
	ID       string `json:"id"`
	Label    string `json:"label"`
	ReadOnly bool   `json:"read_only"`
}

type DeviceCapabilities struct {
	Actions             []string `json:"actions"`
	PowerActionsEnabled bool     `json:"power_actions_enabled"`
	// ServiceControlEnabled mirrors the agent's local --allow-service-control opt-in.
	ServiceControlEnabled bool                 `json:"service_control_enabled"`
	FileRoots             []FileRootCapability `json:"file_roots,omitempty"`
	FileWriteEnabled      bool                 `json:"file_write_enabled"`
	Metrics               []string             `json:"metrics"`
	// Terminal and Tunnels mirror the agent's local opt-ins.
	Terminal bool `json:"terminal,omitempty"`
	Tunnels  bool `json:"tunnels,omitempty"`
	// ScreenReady says whether a screen sharing (VNC) server answers on the
	// device. Absent when the agent does not report it.
	ScreenReady *bool `json:"screen_ready,omitempty"`
	// FileStream means the agent can stream large files.
	FileStream bool `json:"file_stream,omitempty"`
	// WakeRelay means the agent can send magic packets for its neighbours.
	WakeRelay bool `json:"wake_relay,omitempty"`
	// Security means the agent reports its security state; SSHKeys that Orbit may
	// keep a block of keys in the agent user's authorized_keys.
	Security bool `json:"security,omitempty"`
	SSHKeys  bool `json:"ssh_keys,omitempty"`
	// Workloads means the owner allowed containers here (--allow-workloads) and
	// this agent opens their ports to the tailnet.
	Workloads bool `json:"workloads,omitempty"`
	// WorkloadUDP means it can do that for UDP too. Older agents would open TCP.
	WorkloadUDP bool `json:"workload_udp,omitempty"`
	// WorkloadReach is how far the owner lets ports of workloads open beyond the
	// tailnet: empty is not at all, then "home" and "public".
	WorkloadReach string `json:"workload_reach,omitempty"`
	// CI is set when the agent was started with --allow-ci.
	CI *CICapability `json:"ci,omitempty"`
}

// GPU is one adapter as reported by the agent. Absent values were not measurable.
type GPU struct {
	Name               string   `json:"name"`
	Vendor             string   `json:"vendor"`
	UtilizationPercent *float64 `json:"utilization_percent,omitempty"`
	MemoryUsedBytes    *int64   `json:"memory_used_bytes,omitempty"`
	MemoryTotalBytes   *int64   `json:"memory_total_bytes,omitempty"`
	MemoryShared       bool     `json:"memory_shared,omitempty"`
	TemperatureC       *float64 `json:"temperature_c,omitempty"`
	PowerWatts         *float64 `json:"power_watts,omitempty"`
	PowerIncludesCPU   bool     `json:"power_includes_cpu,omitempty"`
	CoreCount          *int     `json:"core_count,omitempty"`
	Source             string   `json:"source"`
}

// Service is the agent's view of one local service adapter.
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
	CheckedAt   *time.Time    `json:"checked_at,omitempty"`
}

// Unit is a service that the system of a device keeps running, found without
// knowing it. Orbit only shows it.
type Unit struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	State string `json:"state"` // running, stopped or failed
	// Main marks what a person cares about; the rest belongs to the system.
	Main        bool       `json:"main"`
	User        bool       `json:"user,omitempty"`
	Ports       []UnitPort `json:"ports,omitempty"`
	MemoryBytes int64      `json:"memory_bytes,omitempty"`
	Since       string     `json:"since,omitempty"`
}

type UnitPort struct {
	Port  int    `json:"port"`
	Local bool   `json:"local,omitempty"` // only the device itself can reach it
	Web   bool   `json:"web,omitempty"`
	Title string `json:"title,omitempty"`
}

// AppState is one locally registered program or system service.
type AppState struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Kind  string `json:"kind"`
	State string `json:"state"`
	Port  int    `json:"port,omitempty"`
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

type DeviceMetrics struct {
	AgentVersion     string         `json:"agent_version,omitempty"`
	Hostname         string         `json:"hostname,omitempty"`
	OS               string         `json:"os,omitempty"`
	OSVersion        string         `json:"os_version,omitempty"`
	Arch             string         `json:"arch,omitempty"`
	UptimeSeconds    *int64         `json:"uptime_seconds,omitempty"`
	BootTime         string         `json:"boot_time,omitempty"`
	CPUModel         string         `json:"cpu_model,omitempty"`
	CPUCores         *int           `json:"cpu_cores,omitempty"`
	CPUUsagePercent  *float64       `json:"cpu_usage_percent,omitempty"`
	LoadAvg1         *float64       `json:"load_avg_1,omitempty"`
	LoadAvg5         *float64       `json:"load_avg_5,omitempty"`
	LoadAvg15        *float64       `json:"load_avg_15,omitempty"`
	MemoryTotalBytes *int64         `json:"memory_total_bytes,omitempty"`
	MemoryUsedBytes  *int64         `json:"memory_used_bytes,omitempty"`
	DiskTotalBytes   *int64         `json:"disk_total_bytes,omitempty"`
	DiskUsedBytes    *int64         `json:"disk_used_bytes,omitempty"`
	BatteryPercent   *float64       `json:"battery_percent,omitempty"`
	BatteryCharging  *bool          `json:"battery_charging,omitempty"`
	OnACPower        *bool          `json:"on_ac_power,omitempty"`
	IPAddresses      []string       `json:"ip_addresses,omitempty"`
	MACAddresses     []string       `json:"mac_addresses,omitempty"`
	Interfaces       []NetInterface `json:"interfaces,omitempty"`
	GPUs             []GPU          `json:"gpus,omitempty"`
	Power            *DevicePower   `json:"power,omitempty"`
	UserIdleSeconds  *int64         `json:"user_idle_seconds,omitempty"`
}

type Device struct {
	ID               string     `json:"id"`
	Group            string     `json:"group"`
	Tags             []string   `json:"tags"`
	Name             string     `json:"name"`
	Slug             string     `json:"slug"`
	Kind             string     `json:"kind"`
	Hostname         string     `json:"hostname"`
	OS               string     `json:"os"`
	OSVersion        string     `json:"os_version"`
	Arch             string     `json:"arch"`
	CPUModel         string     `json:"cpu_model"`
	CPUCores         *int       `json:"cpu_cores,omitempty"`
	MemoryBytes      *int64     `json:"memory_bytes,omitempty"`
	GPUModel         string     `json:"gpu_model"`
	MACAddress       string     `json:"mac_address"`
	BroadcastAddress string     `json:"broadcast_address"`
	WolPort          int        `json:"wol_port"`
	WolSupported     WolSupport `json:"wol_supported"`
	WolNote          string     `json:"wol_note"`
	TailscaleIP      string     `json:"tailscale_ip"`
	LANIP            string     `json:"lan_ip"`
	// Detected from the agent's network report; used when nothing was entered.
	DetectedLANIP       string             `json:"detected_lan_ip,omitempty"`
	DetectedTailscaleIP string             `json:"detected_tailscale_ip,omitempty"`
	Status              DeviceStatus       `json:"status"`
	AgentEnrolled       bool               `json:"agent_enrolled"`
	AgentVersion        string             `json:"agent_version"`
	AgentTokenPrefix    string             `json:"agent_token_prefix"`
	AgentEnrolledAt     *time.Time         `json:"agent_enrolled_at,omitempty"`
	AgentRevokedAt      *time.Time         `json:"agent_revoked_at,omitempty"`
	Capabilities        DeviceCapabilities `json:"capabilities"`
	Metrics             *DeviceMetrics     `json:"metrics,omitempty"`
	Services            []Service          `json:"services"`
	ServicesUpdatedAt   *time.Time         `json:"services_updated_at,omitempty"`
	Notes               string             `json:"notes"`
	IsDemo              bool               `json:"is_demo"`
	LastSeenAt          *time.Time         `json:"last_seen_at,omitempty"`
	LastMetricsAt       *time.Time         `json:"last_metrics_at,omitempty"`
	CreatedAt           time.Time          `json:"created_at"`
	UpdatedAt           time.Time          `json:"updated_at"`
}

type MetricPoint struct {
	RecordedAt         time.Time `json:"recorded_at"`
	CPUUsagePercent    *float64  `json:"cpu_usage_percent,omitempty"`
	MemoryUsedBytes    *int64    `json:"memory_used_bytes,omitempty"`
	MemoryTotalBytes   *int64    `json:"memory_total_bytes,omitempty"`
	DiskUsedBytes      *int64    `json:"disk_used_bytes,omitempty"`
	DiskTotalBytes     *int64    `json:"disk_total_bytes,omitempty"`
	BatteryPercent     *float64  `json:"battery_percent,omitempty"`
	OnACPower          *bool     `json:"on_ac_power,omitempty"`
	UptimeSeconds      *int64    `json:"uptime_seconds,omitempty"`
	LoadAvg1           *float64  `json:"load_avg_1,omitempty"`
	GPUUsagePercent    *float64  `json:"gpu_usage_percent,omitempty"`
	GPUMemoryUsedBytes *int64    `json:"gpu_memory_used_bytes,omitempty"`
	GPUTemperatureC    *float64  `json:"gpu_temperature_c,omitempty"`
}

// MetricBucket is one downsampled history point. Averages cover every heartbeat
// recorded in [Start, Start+bucket). Fields are omitted when no sample had them.
type MetricBucket struct {
	Start             time.Time `json:"t"`
	Samples           int       `json:"samples"`
	CPUAvg            *float64  `json:"cpu_avg,omitempty"`
	CPUMax            *float64  `json:"cpu_max,omitempty"`
	MemoryUsedAvg     *float64  `json:"memory_used_avg,omitempty"`
	MemoryTotal       *int64    `json:"memory_total,omitempty"`
	GPUAvg            *float64  `json:"gpu_avg,omitempty"`
	GPUMax            *float64  `json:"gpu_max,omitempty"`
	GPUMemoryUsedAvg  *float64  `json:"gpu_memory_used_avg,omitempty"`
	GPUTemperatureMax *float64  `json:"gpu_temperature_max,omitempty"`
	DiskUsed          *int64    `json:"disk_used,omitempty"`
	DiskTotal         *int64    `json:"disk_total,omitempty"`
	BatteryAvg        *float64  `json:"battery_avg,omitempty"`
	// PowerKind says what the watts stand for, see the kinds in energy.go.
	PowerAvg  *float64 `json:"power_avg,omitempty"`
	PowerMin  *float64 `json:"power_min,omitempty"`
	PowerMax  *float64 `json:"power_max,omitempty"`
	PowerKind string   `json:"power_kind,omitempty"`
}

type EnrollmentToken struct {
	ID              string     `json:"id"`
	Label           string     `json:"label"`
	TokenPrefix     string     `json:"token_prefix"`
	DeviceID        *string    `json:"device_id,omitempty"`
	CreatedByUserID *string    `json:"created_by_user_id,omitempty"`
	ExpiresAt       time.Time  `json:"expires_at"`
	UsedAt          *time.Time `json:"used_at,omitempty"`
	UsedByDeviceID  *string    `json:"used_by_device_id,omitempty"`
	RevokedAt       *time.Time `json:"revoked_at,omitempty"`
	CreatedAt       time.Time  `json:"created_at"`
}

type WakeRequest struct {
	ID                string     `json:"id"`
	DeviceID          string     `json:"device_id"`
	RequestedByUserID *string    `json:"requested_by_user_id,omitempty"`
	RequestedByEmail  string     `json:"requested_by_email"`
	MACAddress        string     `json:"mac_address"`
	BroadcastAddress  string     `json:"broadcast_address"`
	Port              int        `json:"port"`
	Status            string     `json:"status"`
	ErrorMessage      string     `json:"error_message,omitempty"`
	SentAt            time.Time  `json:"sent_at"`
	ReconnectedAt     *time.Time `json:"reconnected_at,omitempty"`
}

type DeviceAction struct {
	ID                string          `json:"id"`
	DeviceID          string          `json:"device_id"`
	ActionType        string          `json:"action_type"`
	RequestedByUserID *string         `json:"requested_by_user_id,omitempty"`
	RequestedByEmail  string          `json:"requested_by_email"`
	Params            json.RawMessage `json:"params"`
	Status            string          `json:"status"`
	Message           string          `json:"message"`
	DurationMs        *int64          `json:"duration_ms,omitempty"`
	CreatedAt         time.Time       `json:"created_at"`
	CompletedAt       *time.Time      `json:"completed_at,omitempty"`
}

type AuditLog struct {
	ID           int64           `json:"id"`
	ActorUserID  *string         `json:"actor_user_id,omitempty"`
	ActorEmail   string          `json:"actor_email"`
	ActorType    string          `json:"actor_type"`
	DeviceID     *string         `json:"device_id,omitempty"`
	Action       string          `json:"action"`
	ResourceType string          `json:"resource_type"`
	ResourceID   string          `json:"resource_id"`
	Outcome      string          `json:"outcome"`
	IPAddress    string          `json:"ip_address"`
	UserAgent    string          `json:"user_agent"`
	Details      json.RawMessage `json:"details"`
	CreatedAt    time.Time       `json:"created_at"`
}

type Event struct {
	Type      string    `json:"type"`
	Timestamp time.Time `json:"timestamp"`
	Payload   any       `json:"payload"`
}

type AgentEnvelope struct {
	Type      string          `json:"type"`
	ID        string          `json:"id,omitempty"`
	Timestamp time.Time       `json:"timestamp"`
	Payload   json.RawMessage `json:"payload,omitempty"`
}

type HeartbeatPayload struct {
	AgentVersion     string             `json:"agent_version"`
	Hostname         string             `json:"hostname"`
	OS               string             `json:"os"`
	OSVersion        string             `json:"os_version"`
	Arch             string             `json:"arch"`
	UptimeSeconds    *int64             `json:"uptime_seconds,omitempty"`
	BootTime         string             `json:"boot_time,omitempty"`
	CPUModel         string             `json:"cpu_model,omitempty"`
	CPUCores         *int               `json:"cpu_cores,omitempty"`
	CPUUsagePercent  *float64           `json:"cpu_usage_percent,omitempty"`
	LoadAvg1         *float64           `json:"load_avg_1,omitempty"`
	LoadAvg5         *float64           `json:"load_avg_5,omitempty"`
	LoadAvg15        *float64           `json:"load_avg_15,omitempty"`
	MemoryTotalBytes *int64             `json:"memory_total_bytes,omitempty"`
	MemoryUsedBytes  *int64             `json:"memory_used_bytes,omitempty"`
	DiskTotalBytes   *int64             `json:"disk_total_bytes,omitempty"`
	DiskUsedBytes    *int64             `json:"disk_used_bytes,omitempty"`
	BatteryPercent   *float64           `json:"battery_percent,omitempty"`
	BatteryCharging  *bool              `json:"battery_charging,omitempty"`
	OnACPower        *bool              `json:"on_ac_power,omitempty"`
	IPAddresses      []string           `json:"ip_addresses,omitempty"`
	MACAddresses     []string           `json:"mac_addresses,omitempty"`
	Interfaces       []NetInterface     `json:"interfaces,omitempty"`
	WakeMAC          string             `json:"wake_mac,omitempty"`
	MachineID        string             `json:"machine_id,omitempty"`
	UserIdleSeconds  *int64             `json:"user_idle_seconds,omitempty"`
	Capabilities     DeviceCapabilities `json:"capabilities"`
	GPUs             []GPU              `json:"gpus,omitempty"`
	// Power is nil for agents before v0.13.
	Power *PowerReading `json:"power,omitempty"`
	// Draw is what the server made of all sources; agents cannot send it.
	Draw *DevicePower `json:"-"`
	// Services is nil when the agent predates v0.3 (state is then left untouched).
	Services []Service `json:"services,omitempty"`
}

type ActionResultPayload struct {
	ActionID   string `json:"action_id"`
	ActionType string `json:"action_type"`
	Status     string `json:"status"`
	Message    string `json:"message"`
	DurationMs int64  `json:"duration_ms"`
}

type RemoteSession struct {
	ID              string     `json:"id"`
	DeviceID        string     `json:"device_id"`
	UserID          *string    `json:"user_id,omitempty"`
	UserEmail       string     `json:"user_email"`
	Kind            string     `json:"kind"` // "ssh" | "rdp" | "vnc" | "moonlight"
	TargetHost      string     `json:"target_host"`
	TargetPort      int        `json:"target_port"`
	SSHUsername     string     `json:"ssh_username,omitempty"`
	Status          string     `json:"status"` // "pending" | "active" | "closed" | "terminated" | "failed"
	ErrorMessage    string     `json:"error_message,omitempty"`
	StartedAt       time.Time  `json:"started_at"`
	EndedAt         *time.Time `json:"ended_at,omitempty"`
	DurationSeconds *int64     `json:"duration_seconds,omitempty"`
}

type FileEntry struct {
	Name    string    `json:"name"`
	RelPath string    `json:"rel_path"`
	IsDir   bool      `json:"is_dir"`
	Size    int64     `json:"size"`
	ModTime time.Time `json:"mod_time"`
	Mode    string    `json:"mode"`
}

type FileRequestPayload struct {
	Op          string `json:"op"`
	RootID      string `json:"root_id"`
	RelPath     string `json:"rel_path"`
	DataBase64  string `json:"data_base64,omitempty"`
	ExpectedSHA string `json:"expected_sha256,omitempty"`
	Overwrite   bool   `json:"overwrite,omitempty"`
}

type FileResponsePayload struct {
	OK         bool        `json:"ok"`
	Error      string      `json:"error,omitempty"`
	ErrorCode  string      `json:"error_code,omitempty"`
	RootID     string      `json:"root_id,omitempty"`
	RelPath    string      `json:"rel_path,omitempty"`
	Entries    []FileEntry `json:"entries,omitempty"`
	Truncated  bool        `json:"truncated,omitempty"`
	Name       string      `json:"name,omitempty"`
	Size       int64       `json:"size,omitempty"`
	SHA256     string      `json:"sha256,omitempty"`
	IsText     bool        `json:"is_text,omitempty"`
	DataBase64 string      `json:"data_base64,omitempty"`
}

// ---------- Workflows & Jobs (v0.5) ----------

type WorkflowStep struct {
	Type           string `json:"type"` // "wake_device" | "wait_for_online" | "device_action" | "service_action" | "delay" | "notify"
	Label          string `json:"label,omitempty"`
	DeviceID       string `json:"device_id,omitempty"`
	ActionType     string `json:"action_type,omitempty"`
	Service        string `json:"service,omitempty"`
	Target         string `json:"target,omitempty"`
	TimeoutSeconds int    `json:"timeout_seconds,omitempty"`
	DelaySeconds   int    `json:"delay_seconds,omitempty"`
	Message        string `json:"message,omitempty"`
	IdleMinutes    int    `json:"idle_minutes,omitempty"`
}

// Trigger starts a workflow on its own: at a time of day or on a device event.
type Trigger struct {
	Type     string `json:"type"`           // "daily" | "device_online" | "device_offline" | "service_stopped"
	Time     string `json:"time,omitempty"` // "HH:MM", server local time
	DeviceID string `json:"device_id,omitempty"`
	Service  string `json:"service,omitempty"`
	Target   string `json:"target,omitempty"`
}

// Conditions narrow when a trigger may start the workflow. Manual runs ignore them.
type Conditions struct {
	Days         []int  `json:"days,omitempty"` // 0 = Sunday
	From         string `json:"from,omitempty"` // "HH:MM", window may cross midnight
	To           string `json:"to,omitempty"`
	DeviceOnline string `json:"device_online,omitempty"`
}

type Workflow struct {
	ID                      string         `json:"id"`
	Name                    string         `json:"name"`
	Description             string         `json:"description"`
	Enabled                 bool           `json:"enabled"`
	Steps                   []WorkflowStep `json:"steps"`
	ScheduleKind            string         `json:"schedule_kind"` // "manual" | "interval"
	ScheduleIntervalMinutes *int           `json:"schedule_interval_minutes,omitempty"`
	Trigger                 *Trigger       `json:"trigger,omitempty"`
	Conditions              *Conditions    `json:"conditions,omitempty"`
	NextRunAt               *time.Time     `json:"next_run_at,omitempty"`
	LastRunAt               *time.Time     `json:"last_run_at,omitempty"`
	RequiresConfirm         bool           `json:"requires_confirm"`
	MinRole                 Role           `json:"min_role"`
	CreatedByUserID         *string        `json:"created_by_user_id,omitempty"`
	CreatedAt               time.Time      `json:"created_at"`
	UpdatedAt               time.Time      `json:"updated_at"`
}

type JobStepState struct {
	Index       int        `json:"index"`
	Type        string     `json:"type"`
	Label       string     `json:"label"`
	DeviceID    string     `json:"device_id,omitempty"`
	Status      string     `json:"status"` // "pending" | "running" | "succeeded" | "failed" | "skipped"
	Message     string     `json:"message,omitempty"`
	StartedAt   *time.Time `json:"started_at,omitempty"`
	CompletedAt *time.Time `json:"completed_at,omitempty"`
}

type Job struct {
	ID                string         `json:"id"`
	Kind              string         `json:"kind"` // "workflow" | "action" | "wake"
	WorkflowID        *string        `json:"workflow_id,omitempty"`
	WorkflowName      string         `json:"workflow_name,omitempty"`
	DeviceID          *string        `json:"device_id,omitempty"`
	Title             string         `json:"title"`
	TriggeredBy       string         `json:"triggered_by"` // "manual" | "schedule"
	RequestedByUserID *string        `json:"requested_by_user_id,omitempty"`
	RequestedByEmail  string         `json:"requested_by_email"`
	Status            string         `json:"status"` // "queued" | "running" | "succeeded" | "failed" | "cancelled"
	CurrentStep       int            `json:"current_step"`
	TotalSteps        int            `json:"total_steps"`
	Steps             []JobStepState `json:"steps"`
	ErrorMessage      string         `json:"error_message,omitempty"`
	CreatedAt         time.Time      `json:"created_at"`
	StartedAt         *time.Time     `json:"started_at,omitempty"`
	CompletedAt       *time.Time     `json:"completed_at,omitempty"`
}

type JobLog struct {
	ID        int64     `json:"id"`
	JobID     string    `json:"job_id"`
	StepIndex int       `json:"step_index"`
	Level     string    `json:"level"` // "info" | "warn" | "error"
	Message   string    `json:"message"`
	CreatedAt time.Time `json:"created_at"`
}

// ---------- Scoped API / MCP Tokens (v0.6) ----------

type APIToken struct {
	ID          string     `json:"id"`
	Name        string     `json:"name"`
	TokenPrefix string     `json:"token_prefix"`
	UserID      string     `json:"user_id"`
	Role        Role       `json:"role"`
	Scopes      []string   `json:"scopes"`
	ExpiresAt   *time.Time `json:"expires_at,omitempty"`
	LastUsedAt  *time.Time `json:"last_used_at,omitempty"`
	RevokedAt   *time.Time `json:"revoked_at,omitempty"`
	CreatedAt   time.Time  `json:"created_at"`
}

package config

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/vctr/compute-hub/services/agent/internal/actions"
	"github.com/vctr/compute-hub/services/agent/internal/services"
)

type Config struct {
	ServerURL                string   `json:"server_url"`
	DeviceID                 string   `json:"device_id"`
	DeviceName               string   `json:"device_name"`
	AgentToken               string   `json:"agent_token"`
	HeartbeatIntervalSeconds int      `json:"heartbeat_interval_seconds"`
	AllowPowerActions        bool     `json:"allow_power_actions"`
	AllowServiceControl      bool     `json:"allow_service_control"`
	FileRoots                []string `json:"file_roots,omitempty"`
	AllowFileWrite           bool     `json:"allow_file_write"`
	// AllowTerminal permits an interactive shell as this user.
	AllowTerminal bool `json:"allow_terminal"`
	// AllowTunnels permits forwarding TCP ports of this machine, including VNC and RDP.
	AllowTunnels bool `json:"allow_tunnels"`
	// AllowUnlock permits opening this user's own locked session without its password.
	AllowUnlock bool `json:"allow_unlock,omitempty"`
	// AllowSSHKeys permits keeping a marked block of keys in this user's authorized_keys.
	AllowSSHKeys bool `json:"allow_ssh_keys"`
	// AllowSelfUpdate permits installing releases signed with UpdatePublicKey.
	AllowSelfUpdate bool   `json:"allow_self_update"`
	UpdatePublicKey string `json:"update_public_key,omitempty"`
	// AllowCI permits running GitHub Actions jobs in limited containers, within
	// the ceilings below (0 means half of what the container runtime has).
	AllowCI     bool   `json:"allow_ci"`
	CICPUs      int    `json:"ci_cpus,omitempty"`
	CIMemoryMB  int    `json:"ci_memory_mb,omitempty"`
	CIMaxJobs   int    `json:"ci_max_jobs,omitempty"`
	CIImage     string `json:"ci_image,omitempty"`
	CIAllowSudo bool   `json:"ci_allow_sudo,omitempty"`
	// AllowWorkloads permits opening the ports of containers that Orbit runs in the
	// separate workload account of this device. "workloads setup" turns it on.
	AllowWorkloads bool `json:"allow_workloads,omitempty"`
	// WorkloadReach is how far an administrator may open single ports of those
	// containers: "home", "public", or empty for the tailnet only.
	WorkloadReach string `json:"workload_reach,omitempty"`
	// WorkloadAgent marks the config of the agent inside that account. It does
	// nothing but run workloads, whatever else is allowed above.
	WorkloadAgent bool `json:"workload_agent,omitempty"`
	// Apps are programs and services that may be started and stopped by id.
	Apps []services.App `json:"apps,omitempty"`
}

// Allow are the opt-ins for device actions.
func (c Config) Allow() actions.Allow {
	return actions.Allow{Power: c.AllowPowerActions, Unlock: c.AllowUnlock}
}

// DefaultPath is ~/.config/compute-hub/agent.json on macOS/Linux and
// %APPDATA%\ComputeHub\agent.json on Windows.
func DefaultPath() string {
	return defaultPath()
}

var deviceRE = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// ValidDeviceID checks what the server calls this device. The id becomes part of
// commands that a person starts with administrator rights.
func ValidDeviceID(id string) bool { return deviceRE.MatchString(id) }

func Load(path string) (Config, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return Config{}, fmt.Errorf("read config %s: %w", path, err)
	}
	var c Config
	if err := json.Unmarshal(b, &c); err != nil {
		return Config{}, fmt.Errorf("parse config %s: %w", path, err)
	}
	c.ServerURL = strings.TrimRight(strings.TrimSpace(c.ServerURL), "/")
	if c.HeartbeatIntervalSeconds <= 0 {
		c.HeartbeatIntervalSeconds = 15
	}
	if c.ServerURL == "" || c.AgentToken == "" || c.DeviceID == "" {
		return Config{}, fmt.Errorf("config missing required fields (server_url, device_id, agent_token)")
	}
	if !ValidDeviceID(c.DeviceID) {
		return Config{}, fmt.Errorf("config has an invalid device_id")
	}
	return c, nil
}

func Save(path string, c Config) error {
	c.ServerURL = strings.TrimRight(strings.TrimSpace(c.ServerURL), "/")
	if c.HeartbeatIntervalSeconds <= 0 {
		c.HeartbeatIntervalSeconds = 15
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create config directory: %w", err)
	}
	b, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, append(b, '\n'), 0o600); err != nil {
		return fmt.Errorf("write config: %w", err)
	}
	if err := restrictToOwner(tmp); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("restrict config permissions: %w", err)
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("finalize config: %w", err)
	}
	return nil
}

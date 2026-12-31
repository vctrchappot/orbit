package actions

import (
	"github.com/vctr/compute-hub/services/core/internal/model"
)

// Definition describes an allowlisted, predefined device action.
// No arbitrary shell execution is permitted.
type Definition struct {
	ID              string     `json:"id"`
	Label           string     `json:"label"`
	Description     string     `json:"description"`
	MinRole         model.Role `json:"min_role"`
	RequiresConfirm bool       `json:"requires_confirm"`
	Destructive     bool       `json:"destructive"`
	PowerAction     bool       `json:"power_action"`
	// RequiresPassword actions need a signed-in person who re-enters their
	// password. API tokens, MCP, workflows and automations never run them.
	RequiresPassword bool `json:"requires_password,omitempty"`
	// ServiceAction actions take params {service, target} and are dispatched
	// only to agents running with --allow-service-control.
	ServiceAction bool `json:"service_action"`
	// Control is the per-service capability the agent must report for this action.
	Control string `json:"control,omitempty"`
}

var registry = []Definition{
	{
		ID:              "ping_agent",
		Label:           "Ping Agent",
		Description:     "Measure live WebSocket round-trip latency between the control plane and the device agent.",
		MinRole:         model.RoleViewer,
		RequiresConfirm: false,
		Destructive:     false,
		PowerAction:     false,
	},
	{
		ID:              "refresh_metrics",
		Label:           "Refresh Metrics",
		Description:     "Request an immediate real-time system metrics snapshot from the connected agent.",
		MinRole:         model.RoleOperator,
		RequiresConfirm: false,
		Destructive:     false,
		PowerAction:     false,
	},
	{
		ID:              "lock_screen",
		Label:           "Lock Screen",
		Description:     "Lock the interactive desktop session immediately without weakening OS security.",
		MinRole:         model.RoleOperator,
		RequiresConfirm: false,
		Destructive:     false,
		PowerAction:     false,
	},
	{
		ID:          "wake_screen",
		Label:       "Wake Screen",
		Description: "Turn the display of a running device on. A locked session stays locked.",
		MinRole:     model.RoleOperator,
	},
	{
		ID:               "unlock_screen",
		Label:            "Unlock Screen",
		Description:      "Open the locked desktop session. Uses the system on Linux (--allow-unlock), elsewhere the screen sharing of the device.",
		MinRole:          model.RoleAdmin,
		RequiresPassword: true,
	},
	{
		ID:              "sleep",
		Label:           "Sleep",
		Description:     "Put the device to sleep. Requires opt-in power actions enabled on the agent.",
		MinRole:         model.RoleOperator,
		RequiresConfirm: true,
		Destructive:     true,
		PowerAction:     true,
	},
	{
		ID:              "restart",
		Label:           "Restart",
		Description:     "Initiate a clean OS restart. On FileVault-enabled Macs, local unlock is required after reboot.",
		MinRole:         model.RoleAdmin,
		RequiresConfirm: true,
		Destructive:     true,
		PowerAction:     true,
	},
	{
		ID:              "shutdown",
		Label:           "Shut Down",
		Description:     "Initiate a clean OS shutdown. Cold-boot WoL is unsupported on Apple Silicon Wi-Fi.",
		MinRole:         model.RoleAdmin,
		RequiresConfirm: true,
		Destructive:     true,
		PowerAction:     true,
	},
	{
		ID:              "update_agent",
		Label:           "Update Agent",
		Description:     "Install the signed agent release and restart the agent. Requires opt-in self-update on the device; a version that cannot reconnect is rolled back.",
		MinRole:         model.RoleAdmin,
		RequiresConfirm: true,
	},
	{
		ID:            "service_start",
		Label:         "Start service",
		Description:   "Start Ollama, or a Docker container, through the agent's allowlisted service adapter.",
		MinRole:       model.RoleOperator,
		ServiceAction: true,
		Control:       "start",
	},
	{
		ID:              "service_stop",
		Label:           "Stop service",
		Description:     "Stop Ollama, or a Docker container. Anything using it will be interrupted.",
		MinRole:         model.RoleOperator,
		RequiresConfirm: true,
		Destructive:     true,
		ServiceAction:   true,
		Control:         "stop",
	},
	{
		ID:              "service_restart",
		Label:           "Restart service",
		Description:     "Restart Ollama, or a Docker container. Requests in flight will fail.",
		MinRole:         model.RoleOperator,
		RequiresConfirm: true,
		Destructive:     true,
		ServiceAction:   true,
		Control:         "restart",
	},
	{
		ID:              "model_unload",
		Label:           "Unload model",
		Description:     "Unload an Ollama model from memory to free RAM/VRAM. It reloads on the next request.",
		MinRole:         model.RoleOperator,
		RequiresConfirm: true,
		ServiceAction:   true,
		Control:         "unload_model",
	},
}

func All() []Definition {
	out := make([]Definition, len(registry))
	copy(out, registry)
	return out
}

func Lookup(id string) (Definition, bool) {
	for _, d := range registry {
		if d.ID == id {
			return d, true
		}
	}
	return Definition{}, false
}

// Package security rates what devices report about themselves, compares it with
// profiles and signs the typed changes that the optional helper carries out.
package security

import (
	"encoding/json"
	"time"
)

// The types below mirror those of the agent (internal/posture, sshconf,
// firewall and helper). contracts/helper-command.json keeps both sides honest.

type Report struct {
	CollectedAt time.Time      `json:"collected_at"`
	OS          string         `json:"os"`
	User        string         `json:"user"`
	SSH         *SSH           `json:"ssh,omitempty"`
	Keys        []Key          `json:"keys"`
	Firewall    *FirewallState `json:"firewall,omitempty"`
	Ports       []Port         `json:"ports"`
	PublicIP    bool           `json:"public_ip"`
	Tailscale   *Tailscale     `json:"tailscale,omitempty"`
	Updates     *Updates       `json:"updates,omitempty"`
	Logins      *Logins        `json:"logins,omitempty"`
	Sessions    []Session      `json:"sessions"`
	Accounts    []Account      `json:"accounts"`
	Privileged  *Privileged    `json:"privileged,omitempty"`
	Protection  Protection     `json:"protection"`
	Helper      Helper         `json:"helper"`
	// Opened are ports of workloads that an administrator opened beyond the tailnet.
	Opened  []Opened          `json:"opened"`
	Unknown map[string]string `json:"unknown"`
}

type Opened struct {
	Port     int    `json:"port"`
	Protocol string `json:"protocol"`
	Reach    string `json:"reach"`
	Name     string `json:"name"`
}

type SSH struct {
	Installed bool       `json:"installed"`
	Running   bool       `json:"running"`
	Config    *SSHConfig `json:"config,omitempty"`
}

type SSHConfig struct {
	PasswordAuth  bool     `json:"password_auth"`
	RootLogin     string   `json:"root_login"`
	PubkeyAuth    bool     `json:"pubkey_auth"`
	Ports         []int    `json:"ports"`
	AllowUsers    []string `json:"allow_users"`
	MaxAuthTries  int      `json:"max_auth_tries"`
	X11Forwarding bool     `json:"x11_forwarding"`
	Overrides     []string `json:"overrides,omitempty"`
}

type Key struct {
	Type        string `json:"type"`
	Bits        int    `json:"bits,omitempty"`
	Fingerprint string `json:"fingerprint"`
	Comment     string `json:"comment"`
	Options     string `json:"options,omitempty"`
	Managed     bool   `json:"managed"`
}

type Port struct {
	Port    int    `json:"port"`
	Address string `json:"address"`
	Scope   string `json:"scope"`
	Process string `json:"process,omitempty"`
}

type Tailscale struct {
	Installed bool       `json:"installed"`
	State     string     `json:"state,omitempty"`
	Version   string     `json:"version,omitempty"`
	Name      string     `json:"name,omitempty"`
	KeyExpiry *time.Time `json:"key_expiry,omitempty"`
	Peers     []struct {
		Name   string `json:"name"`
		OS     string `json:"os"`
		Online bool   `json:"online"`
		Path   string `json:"path,omitempty"`
	} `json:"peers"`
	Served []string `json:"served"`
	Funnel []string `json:"funnel"`
	SSH    *bool    `json:"ssh,omitempty"`
	Health []string `json:"health"`
}

type Updates struct {
	Total     int        `json:"total"`
	Security  *int       `json:"security,omitempty"`
	Items     []string   `json:"items"`
	Reboot    bool       `json:"reboot"`
	Automatic *bool      `json:"automatic,omitempty"`
	CheckedAt *time.Time `json:"checked_at,omitempty"`
}

type Logins struct {
	Failed  int `json:"failed"`
	Sources []struct {
		Address string `json:"address"`
		User    string `json:"user"`
		Count   int    `json:"count"`
	} `json:"sources"`
}

type Session struct {
	User string `json:"user"`
	Line string `json:"line"`
	From string `json:"from,omitempty"`
}

type Account struct {
	Name  string `json:"name"`
	Admin bool   `json:"admin"`
}

type Privileged struct {
	Total int      `json:"total"`
	Other []string `json:"other"`
}

type Protection struct {
	DiskEncryption  *bool `json:"disk_encryption,omitempty"`
	SecureBoot      *bool `json:"secure_boot,omitempty"`
	SystemIntegrity *bool `json:"system_integrity,omitempty"`
	ProgramCheck    *bool `json:"program_check,omitempty"`
}

type Helper struct {
	Installed bool          `json:"installed"`
	Error     string        `json:"error,omitempty"`
	Status    *HelperStatus `json:"status,omitempty"`
}

type HelperStatus struct {
	Version     string         `json:"version"`
	Enabled     bool           `json:"enabled"`
	Allow       []string       `json:"allow"`
	AllowWeaken bool           `json:"allow_weaken"`
	KeyID       string         `json:"key_id"`
	Pending     *Pending       `json:"pending,omitempty"`
	Backups     []Backup       `json:"backups"`
	SSH         *SSHConfig     `json:"ssh,omitempty"`
	Firewall    *FirewallState `json:"firewall,omitempty"`
}

type Pending struct {
	ChangeID string    `json:"change_id"`
	BackupID string    `json:"backup_id"`
	Deadline time.Time `json:"deadline"`
}

type Backup struct {
	ID        string    `json:"id"`
	ChangeID  string    `json:"change_id"`
	CreatedAt time.Time `json:"created_at"`
	Areas     []string  `json:"areas"`
	Summary   string    `json:"summary"`
}

type FirewallState struct {
	Engine         string   `json:"engine"`
	Enabled        *bool    `json:"enabled,omitempty"`
	DefaultInbound string   `json:"default_inbound,omitempty"`
	Stealth        *bool    `json:"stealth,omitempty"`
	Rules          []Rule   `json:"rules"`
	Foreign        []string `json:"foreign"`
	Complete       bool     `json:"complete"`
	Features       []string `json:"features"`
	Note           string   `json:"note,omitempty"`
}

type Rule struct {
	ID        string `json:"id"`
	Action    string `json:"action"`
	Protocol  string `json:"protocol"`
	Port      int    `json:"port"`
	PortEnd   int    `json:"port_end,omitempty"`
	Source    string `json:"source,omitempty"`
	Interface string `json:"interface,omitempty"`
	Label     string `json:"label,omitempty"`
}

// ---------- changes ----------

type SSHSettings struct {
	PasswordAuth  *bool     `json:"password_auth,omitempty"`
	RootLogin     *string   `json:"root_login,omitempty"`
	PubkeyAuth    *bool     `json:"pubkey_auth,omitempty"`
	Ports         []int     `json:"ports,omitempty"`
	AllowUsers    *[]string `json:"allow_users,omitempty"`
	MaxAuthTries  *int      `json:"max_auth_tries,omitempty"`
	X11Forwarding *bool     `json:"x11_forwarding,omitempty"`
}

type FirewallSettings struct {
	Enabled        *bool   `json:"enabled,omitempty"`
	DefaultInbound string  `json:"default_inbound,omitempty"`
	Stealth        *bool   `json:"stealth,omitempty"`
	Rules          *[]Rule `json:"rules,omitempty"`
}

// Change holds typed settings only. There is no field for a command.
type Change struct {
	SSH      *SSHSettings      `json:"ssh,omitempty"`
	Firewall *FirewallSettings `json:"firewall,omitempty"`
}

func (c Change) Empty() bool {
	b, _ := json.Marshal(c)
	return string(b) == "{}" || string(b) == `{"ssh":{}}` || string(b) == `{"firewall":{}}` || string(b) == `{"ssh":{},"firewall":{}}`
}

type Step struct {
	Setting string `json:"setting"`
	From    string `json:"from"`
	To      string `json:"to"`
	Weakens bool   `json:"weakens,omitempty"`
}

type Plan struct {
	Steps    []Step   `json:"steps"`
	Warnings []string `json:"warnings,omitempty"`
}

// HelperResponse is the helper's answer to a signed command.
type HelperResponse struct {
	OK      bool          `json:"ok"`
	Code    string        `json:"code,omitempty"`
	Message string        `json:"message,omitempty"`
	Plan    *Plan         `json:"plan,omitempty"`
	Status  *HelperStatus `json:"status,omitempty"`
}

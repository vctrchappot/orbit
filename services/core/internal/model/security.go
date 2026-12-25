package model

import (
	"slices"
	"time"

	"github.com/vctr/compute-hub/services/core/internal/security"
)

// Permissions that access rules can take away.
const (
	PermSSH           = "ssh"
	PermTerminal      = "terminal"
	PermFiles         = "files"
	PermFilesWrite    = "files_write"
	PermRemoteDesktop = "remote_desktop"
	PermPorts         = "ports"
	PermPower         = "power"
	PermServices      = "services"
	PermManage        = "manage"
	PermSecurity      = "security"
)

var Permissions = []string{PermSSH, PermTerminal, PermFiles, PermFilesWrite, PermRemoteDesktop, PermPorts, PermPower, PermServices, PermManage, PermSecurity}

// AccessRule takes permissions away from a role or one user, on one device or
// on all. A rule can never grant more than the role already allows.
type AccessRule struct {
	ID        string    `json:"id"`
	DeviceID  string    `json:"device_id"` // empty for all devices
	UserID    string    `json:"user_id"`   // empty when the rule is for a role
	Role      Role      `json:"role"`
	Denied    []string  `json:"denied"`
	CreatedBy string    `json:"created_by"`
	CreatedAt time.Time `json:"created_at"`
}

// Denies reports whether the rule takes the permission from this user.
func (a AccessRule) Denies(u User, deviceID, permission string) bool {
	if a.DeviceID != "" && a.DeviceID != deviceID {
		return false
	}
	if a.UserID != "" && a.UserID != u.ID || a.UserID == "" && a.Role != u.Role {
		return false
	}
	// Somebody must always be able to undo a rule.
	if permission == PermSecurity && u.Role == RoleAdmin {
		return false
	}
	// Writing files needs reading them.
	return slices.Contains(a.Denied, permission) || permission == PermFilesWrite && slices.Contains(a.Denied, PermFiles)
}

// SSHKey is a public key that Orbit puts on devices.
type SSHKey struct {
	ID          string         `json:"id"`
	Label       string         `json:"label"`
	PublicKey   string         `json:"public_key"`
	Fingerprint string         `json:"fingerprint"`
	Type        string         `json:"type"`
	From        []string       `json:"from"`
	ExpiresAt   *time.Time     `json:"expires_at,omitempty"`
	RevokedAt   *time.Time     `json:"revoked_at,omitempty"`
	ReplacedBy  string         `json:"replaced_by,omitempty"`
	CreatedBy   string         `json:"created_by"`
	CreatedAt   time.Time      `json:"created_at"`
	Devices     []SSHKeyDevice `json:"devices"`
}

type SSHKeyDevice struct {
	DeviceID string     `json:"device_id"`
	State    string     `json:"state"` // pending, active, removing or removed
	Message  string     `json:"message,omitempty"`
	SyncedAt *time.Time `json:"synced_at,omitempty"`
}

// Status of a security change.
const (
	ChangeWaiting   = "waiting"   // for a person at the device (manual mode)
	ChangeChecking  = "checking"  // the way back in is tested first
	ChangeApplying  = "applying"  //
	ChangeVerifying = "verifying" //
	ChangeConfirm   = "confirm"   // applied; undone unless kept
	ChangeKept      = "kept"
	ChangeUndone    = "undone"
	ChangeRefused   = "refused" // nothing was changed
	ChangeFailed    = "failed"
)

// ChangeCheck is one test before or after a change.
type ChangeCheck struct {
	Name   string `json:"name"`
	Result string `json:"result"` // ok, failed or skipped
	Detail string `json:"detail,omitempty"`
}

type SecurityChange struct {
	ID          string          `json:"id"`
	DeviceID    string          `json:"device_id"`
	Kind        string          `json:"kind"` // change or restore
	Mode        string          `json:"mode"` // helper or manual
	Status      string          `json:"status"`
	Change      security.Change `json:"change"`
	BackupID    string          `json:"backup_id,omitempty"`
	Steps       []security.Step `json:"steps"`
	Checks      []ChangeCheck   `json:"checks"`
	Message     string          `json:"message,omitempty"`
	RequestedBy string          `json:"requested_by"`
	UserID      string          `json:"-"`
	Deadline    *time.Time      `json:"deadline,omitempty"`
	CreatedAt   time.Time       `json:"created_at"`
	UpdatedAt   time.Time       `json:"updated_at"`
}

// Open reports whether the change is still going on.
func (c SecurityChange) Open() bool {
	return !slices.Contains([]string{ChangeKept, ChangeUndone, ChangeRefused, ChangeFailed}, c.Status)
}

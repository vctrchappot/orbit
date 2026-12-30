package model

import (
	"slices"
	"time"
)

// ServiceScopes are all that a service account can be allowed. The contract is
// contracts/service-api/v1.yaml.
var ServiceScopes = []string{
	"nodes:read", "blueprints:read", "blueprints:propose",
	"workloads:read", "workloads:deploy", "workloads:operate", "workloads:delete", "secrets:write",
	"metrics:read", "logs:read", "events:read",
	"backups:read", "backups:write", "backups:restore", "backups:delete",
	"registries:manage",
}

// ServiceAccount is another system that may run workloads.
type ServiceAccount struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// SponsorID is the administrator who vouches for it; empty when that person is gone.
	SponsorID string   `json:"sponsor_id"`
	Disabled  bool     `json:"disabled"`
	Scopes    []string `json:"scopes"`
	// Networks it may call from: loopback and tailnet addresses only.
	Networks []string `json:"networks"`
	// Devices it may use. None means none.
	Devices   []string     `json:"devices"`
	Quota     ServiceQuota `json:"quota"`
	CreatedAt time.Time    `json:"created_at"`
	UpdatedAt time.Time    `json:"updated_at"`
}

func (a ServiceAccount) Has(scope string) bool { return slices.Contains(a.Scopes, scope) }

// ServiceQuota limits all workloads of an account together, Backups each of them.
type ServiceQuota struct {
	Workloads int     `json:"workloads"`
	MemoryMB  int     `json:"memory_mb"`
	CPUs      float64 `json:"cpus"`
	PIDs      int     `json:"pids"`
	Ports     int     `json:"ports"`
	DataMB    int     `json:"data_mb"`
	Backups   int     `json:"backups"`
}

type ServiceCredential struct {
	ID         string     `json:"id"`
	AccountID  string     `json:"service_account_id"`
	Label      string     `json:"label"`
	Prefix     string     `json:"token_prefix"`
	ExpiresAt  time.Time  `json:"expires_at"`
	LastUsedAt *time.Time `json:"last_used_at,omitempty"`
	RevokedAt  *time.Time `json:"revoked_at,omitempty"`
	CreatedBy  string     `json:"created_by"`
	CreatedAt  time.Time  `json:"created_at"`
}

// Status of a blueprint.
const (
	BlueprintPending  = "pending"
	BlueprintApproved = "approved"
	BlueprintRejected = "rejected"
	BlueprintRevoked  = "revoked"
)

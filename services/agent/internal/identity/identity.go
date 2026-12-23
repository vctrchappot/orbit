// Package identity derives a stable identifier for this machine, so enrolling
// again keeps the same device record instead of creating a twin.
package identity

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"sync"
)

var (
	once sync.Once
	id   string
)

// MachineID is a hash of the operating system's machine identifier, or "" when
// none can be read. The raw value never leaves the machine.
func MachineID(ctx context.Context) string {
	once.Do(func() { id = hash(rawID(ctx)) })
	return id
}

func hash(raw string) string {
	raw = strings.ToLower(strings.TrimSpace(raw))
	if raw == "" {
		return ""
	}
	sum := sha256.Sum256([]byte("orbit-machine:" + raw))
	return hex.EncodeToString(sum[:16])
}

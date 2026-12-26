// Package helper is the privileged part of Orbit's security management. It is
// a separate program that the owner installs on a device by hand. It accepts a
// fixed set of typed commands over a local socket, each signed by the control
// plane and used once, and it keeps no network port.
//
// Three things have to agree before anything changes: the caller is the user
// it was installed for, the command carries a valid signature for this device,
// and the policy on this device allows it.
package helper

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"time"

	"github.com/vctr/compute-hub/services/agent/internal/firewall"
	"github.com/vctr/compute-hub/services/agent/internal/sshconf"
)

// Version of the helper program, stamped at build time like the agent's.
var Version = "0.16.0"

// The commands a control plane can sign. There is no way to run anything else.
const (
	ActionPlan     = "plan"     // say what would change
	ActionApply    = "apply"    // change, then wait for keep
	ActionKeep     = "keep"     // make the pending change final
	ActionRollback = "rollback" // undo the pending change now
	ActionRestore  = "restore"  // go back to a backup, then wait for keep
	ActionDisable  = "disable"  // refuse changes until enabled on the device
)

const signingContext = "orbit-helper-v1\n"

// maxActor bounds the only free text of a command. It goes into the log.
const maxActor = 256

// maxCommandAge bounds how long a signed command can be used.
const maxCommandAge = 5 * time.Minute

// Change is what an apply or plan command wants. Only typed settings exist.
type Change struct {
	SSH      *sshconf.Settings  `json:"ssh,omitempty"`
	Firewall *firewall.Settings `json:"firewall,omitempty"`
}

// Command is the signed content.
type Command struct {
	Version   int       `json:"v"`
	DeviceID  string    `json:"device_id"`
	Nonce     string    `json:"nonce"`
	IssuedAt  time.Time `json:"issued_at"`
	Action    string    `json:"action"`
	ChangeID  string    `json:"change_id,omitempty"`
	BackupID  string    `json:"backup_id,omitempty"`
	Change    *Change   `json:"change,omitempty"`
	KeepAfter int       `json:"keep_within_seconds,omitempty"`
	Actor     string    `json:"actor,omitempty"` // who asked, for the log on the device
}

// Envelope carries the exact signed bytes.
type Envelope struct {
	Payload   string `json:"payload"`
	Signature string `json:"signature"`
}

// Request is one line on the socket. Op "status" needs no signature.
type Request struct {
	Op       string    `json:"op"` // status or command
	Envelope *Envelope `json:"envelope,omitempty"`
}

// Step is one difference a change makes, in words.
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

type Backup struct {
	ID        string    `json:"id"`
	ChangeID  string    `json:"change_id"`
	CreatedAt time.Time `json:"created_at"`
	Areas     []string  `json:"areas"`
	Summary   string    `json:"summary"`
}

type Pending struct {
	ChangeID string    `json:"change_id"`
	BackupID string    `json:"backup_id"`
	Deadline time.Time `json:"deadline"`
}

// Status describes the helper and what it can see.
type Status struct {
	Version     string             `json:"version"`
	Enabled     bool               `json:"enabled"`
	Allow       []string           `json:"allow"`
	AllowWeaken bool               `json:"allow_weaken"`
	KeyID       string             `json:"key_id"`
	Pending     *Pending           `json:"pending,omitempty"`
	Backups     []Backup           `json:"backups"`
	SSH         *sshconf.Effective `json:"ssh,omitempty"`
	Firewall    *firewall.State    `json:"firewall,omitempty"`
}

// Response answers every request. Code is stable, Message is for people.
type Response struct {
	OK      bool    `json:"ok"`
	Code    string  `json:"code,omitempty"`
	Message string  `json:"message,omitempty"`
	Plan    *Plan   `json:"plan,omitempty"`
	Status  *Status `json:"status,omitempty"`
}

// Refusal is an error with a stable code.
type Refusal struct{ Code, Message string }

func (r Refusal) Error() string { return r.Message }

func refuse(code, format string, args ...any) error {
	return Refusal{code, fmt.Sprintf(format, args...)}
}

// KeyID is the short form of a public key that people compare.
func KeyID(pub ed25519.PublicKey) string {
	s := base64.RawStdEncoding.EncodeToString(pub)
	if len(s) < 12 {
		return ""
	}
	return s[:12]
}

func ParseKey(s string) (ed25519.PublicKey, error) {
	b, err := base64.StdEncoding.DecodeString(s)
	if err != nil || len(b) != ed25519.PublicKeySize {
		return nil, errors.New("the server key must be a base64 encoded ed25519 public key")
	}
	return b, nil
}

// Seal signs a command. Only tests and the control plane's twin of it do this.
func Seal(key ed25519.PrivateKey, c Command) (Envelope, error) {
	raw, err := json.Marshal(c)
	if err != nil {
		return Envelope{}, err
	}
	sig := ed25519.Sign(key, append([]byte(signingContext), raw...))
	return Envelope{base64.StdEncoding.EncodeToString(raw), base64.StdEncoding.EncodeToString(sig)}, nil
}

var (
	nonceRE  = regexp.MustCompile(`^[A-Za-z0-9_-]{16,64}$`)
	changeRE = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
)

// Open checks the signature first and only then looks at the content.
func Open(pub ed25519.PublicKey, deviceID string, e Envelope, now time.Time) (Command, error) {
	var c Command
	raw, err1 := base64.StdEncoding.DecodeString(e.Payload)
	sig, err2 := base64.StdEncoding.DecodeString(e.Signature)
	if err1 != nil || err2 != nil || len(pub) != ed25519.PublicKeySize || !ed25519.Verify(pub, append([]byte(signingContext), raw...), sig) {
		return c, refuse("bad_signature", "The command is not signed by the Orbit server this helper was installed for.")
	}
	if err := strictJSON(raw, &c); err != nil || c.Version != 1 {
		return Command{}, refuse("bad_command", "The helper does not understand this command. Update the helper.")
	}
	switch {
	case c.DeviceID != deviceID:
		return Command{}, refuse("wrong_device", "The command is meant for another device.")
	case len(c.Actor) > maxActor || !nonceRE.MatchString(c.Nonce) || (c.ChangeID != "" && !changeRE.MatchString(c.ChangeID)) || (c.BackupID != "" && !changeRE.MatchString(c.BackupID)):
		return Command{}, refuse("bad_command", "The command is malformed.")
	case now.Sub(c.IssuedAt) > maxCommandAge || c.IssuedAt.Sub(now) > maxCommandAge:
		return Command{}, refuse("expired", "The command is too old, or the clocks of the server and this device differ by more than five minutes.")
	}
	return c, nil
}

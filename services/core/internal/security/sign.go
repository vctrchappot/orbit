package security

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	ActionPlan     = "plan"
	ActionApply    = "apply"
	ActionKeep     = "keep"
	ActionRollback = "rollback"
	ActionRestore  = "restore"
	ActionDisable  = "disable"

	signingContext = "orbit-helper-v1\n"
	// KeepWithin is how long an applied change waits for its confirmation.
	KeepWithin = 5 * time.Minute
)

// Command is what a helper carries out, after it checked the signature.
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
	Actor     string    `json:"actor,omitempty"`
}

type Envelope struct {
	Payload   string `json:"payload"`
	Signature string `json:"signature"`
}

// Signer holds the key that helpers trust. It exists only on the server, in a
// 0600 file beside the database.
type Signer struct{ key ed25519.PrivateKey }

func NewSigner(seed []byte) Signer { return Signer{ed25519.NewKeyFromSeed(seed)} }

// LoadSigner reads the key, or creates it on the first start.
func LoadSigner(path string) (Signer, error) {
	raw, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		seed := make([]byte, ed25519.SeedSize)
		if _, err := rand.Read(seed); err != nil {
			return Signer{}, err
		}
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return Signer{}, err
		}
		// O_EXCL: a second start at the same time must not replace the key.
		f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err != nil {
			return Signer{}, err
		}
		_, werr := f.WriteString(base64.StdEncoding.EncodeToString(seed) + "\n")
		return NewSigner(seed), errors.Join(werr, f.Close())
	}
	if err != nil {
		return Signer{}, err
	}
	seed, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(raw)))
	if err != nil || len(seed) != ed25519.SeedSize {
		return Signer{}, fmt.Errorf("%s is damaged", path)
	}
	return NewSigner(seed), nil
}

func (s Signer) PublicKey() string {
	return base64.StdEncoding.EncodeToString(s.key.Public().(ed25519.PublicKey))
}

// KeyID is what people compare with the output of the helper's installer.
func (s Signer) KeyID() string { return s.PublicKey()[:12] }

func (s Signer) Seal(c Command) (Envelope, error) {
	c.Version = 1
	if c.Nonce == "" {
		b := make([]byte, 16)
		if _, err := rand.Read(b); err != nil {
			return Envelope{}, err
		}
		c.Nonce = hex.EncodeToString(b)
	}
	if c.IssuedAt.IsZero() {
		c.IssuedAt = time.Now().UTC()
	}
	raw, err := json.Marshal(c)
	if err != nil {
		return Envelope{}, err
	}
	sig := ed25519.Sign(s.key, append([]byte(signingContext), raw...))
	return Envelope{base64.StdEncoding.EncodeToString(raw), base64.StdEncoding.EncodeToString(sig)}, nil
}

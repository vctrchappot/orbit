// Package update implements signed agent self-updates.
//
// The control plane only transports releases. What an agent installs is decided
// by an ed25519 signature made with a key that never lives on the control plane
// and whose public half the device owner configured locally.
package update

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// ActionType is the allowlisted control-plane action that triggers an update.
const ActionType = "update_agent"

const maxArtifactBytes = 200 << 20

type Artifact struct {
	OS     string `json:"os"`
	Arch   string `json:"arch"`
	Name   string `json:"name"`
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`
}

type Manifest struct {
	Version   string     `json:"version"`
	CreatedAt time.Time  `json:"created_at"`
	Artifacts []Artifact `json:"artifacts"`
}

// BinaryNames lists the only file names an update may ever write.
var BinaryNames = []string{"compute-hub-agent", "compute-hub-agent.exe", "compute-hub-agentw.exe"}

// HelperNames are the files of the optional privileged helper. It has a manifest
// of its own: agents would refuse one that lists files they do not know.
var HelperNames = []string{"orbit-helper", "orbit-helper.exe"}

var (
	versionRE = regexp.MustCompile(`^\d{1,5}\.\d{1,5}\.\d{1,5}$`)
	sha256RE  = regexp.MustCompile(`^[0-9a-f]{64}$`)
	platforms = map[string]bool{"darwin": true, "linux": true, "windows": true, "amd64": true, "arm64": true}
)

// GenerateKey returns a new base64 encoded public key and private seed.
func GenerateKey() (public, private string, err error) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return "", "", err
	}
	return base64.StdEncoding.EncodeToString(pub), base64.StdEncoding.EncodeToString(priv.Seed()), nil
}

func ParsePublicKey(s string) (ed25519.PublicKey, error) {
	b, err := base64.StdEncoding.DecodeString(strings.TrimSpace(s))
	if err != nil || len(b) != ed25519.PublicKeySize {
		return nil, errors.New("update key must be a base64 encoded ed25519 public key")
	}
	return ed25519.PublicKey(b), nil
}

// Sign signs the exact manifest bytes with a base64 private seed.
func Sign(manifest []byte, private string) (string, error) {
	seed, err := base64.StdEncoding.DecodeString(strings.TrimSpace(private))
	if err != nil || len(seed) != ed25519.SeedSize {
		return "", errors.New("invalid private key file")
	}
	return base64.StdEncoding.EncodeToString(ed25519.Sign(ed25519.NewKeyFromSeed(seed), manifest)), nil
}

// Verify checks the signature before parsing, then validates every field.
func Verify(pub ed25519.PublicKey, manifest []byte, signature string) (Manifest, error) {
	return verify(pub, manifest, signature, BinaryNames)
}

// VerifyHelper does the same for a manifest of the helper.
func VerifyHelper(pub ed25519.PublicKey, manifest []byte, signature string) (Manifest, error) {
	return verify(pub, manifest, signature, HelperNames)
}

func verify(pub ed25519.PublicKey, manifest []byte, signature string, names []string) (Manifest, error) {
	sig, err := base64.StdEncoding.DecodeString(strings.TrimSpace(signature))
	if err != nil || !ed25519.Verify(pub, manifest, sig) {
		return Manifest{}, errors.New("release signature is not valid for the configured update key")
	}
	var m Manifest
	if err := json.Unmarshal(manifest, &m); err != nil {
		return Manifest{}, fmt.Errorf("parse manifest: %w", err)
	}
	if !versionRE.MatchString(m.Version) {
		return Manifest{}, fmt.Errorf("invalid release version %q", m.Version)
	}
	for _, a := range m.Artifacts {
		if !platforms[a.OS] || !platforms[a.Arch] || !slices.Contains(names, a.Name) || !sha256RE.MatchString(a.SHA256) || a.Size <= 0 || a.Size > maxArtifactBytes {
			return Manifest{}, fmt.Errorf("invalid artifact %q in manifest", a.Name)
		}
	}
	return m, nil
}

// Newer reports whether version a is strictly newer than b (x.y.z).
func Newer(a, b string) bool {
	if !versionRE.MatchString(a) || !versionRE.MatchString(b) {
		return false
	}
	as, bs := strings.Split(a, "."), strings.Split(b, ".")
	for i := range as {
		x, _ := strconv.Atoi(as[i])
		y, _ := strconv.Atoi(bs[i])
		if x != y {
			return x > y
		}
	}
	return false
}

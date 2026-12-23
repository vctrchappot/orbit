// Package selfupdate installs signed Orbit server releases with automatic rollback.
//
// A release is a bundle (tar.gz) plus a descriptor signed with the owner's
// ed25519 release key. The public half is placed on the server at install time
// and is never changed by an update.
package selfupdate

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"
)

const (
	// Kind separates server manifests from anything else signed with the same key.
	Kind           = "orbit-server"
	maxBundleBytes = 500 << 20
)

// BundleName is the file name of the server bundle for this machine.
func BundleName() string { return Kind + "-" + runtime.GOOS + "-" + runtime.GOARCH + ".tar.gz" }

// DescriptorName accompanies the bundle and carries the signed manifest.
func DescriptorName() string {
	return Kind + "-" + runtime.GOOS + "-" + runtime.GOARCH + ".release.json"
}

var (
	versionRE = regexp.MustCompile(`^\d{1,5}\.\d{1,5}\.\d{1,5}$`)
	sha256RE  = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

// Manifest describes one server bundle.
type Manifest struct {
	Kind      string    `json:"kind"`
	Version   string    `json:"version"`
	OS        string    `json:"os"`
	Arch      string    `json:"arch"`
	SHA256    string    `json:"sha256"`
	Size      int64     `json:"size"`
	CreatedAt time.Time `json:"created_at"`
}

type descriptor struct {
	Manifest  string `json:"manifest"`
	Signature string `json:"signature"`
}

// LoadPublicKey reads the base64 key file written by the installer.
func LoadPublicKey(path string) (ed25519.PublicKey, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("no release key configured on this server (%s)", path)
	}
	b, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(raw)))
	if err != nil || len(b) != ed25519.PublicKeySize {
		return nil, errors.New("the configured release key is not a valid ed25519 public key")
	}
	return ed25519.PublicKey(b), nil
}

// Verify checks the signature of a descriptor before trusting anything in it.
func Verify(pub ed25519.PublicKey, raw []byte) (Manifest, error) {
	var d descriptor
	if err := json.Unmarshal(raw, &d); err != nil {
		return Manifest{}, errors.New("the release file is not a release descriptor")
	}
	body, err1 := base64.StdEncoding.DecodeString(d.Manifest)
	sig, err2 := base64.StdEncoding.DecodeString(strings.TrimSpace(d.Signature))
	if err1 != nil || err2 != nil || !ed25519.Verify(pub, body, sig) {
		return Manifest{}, errors.New("release signature is not valid for this server's release key")
	}
	var m Manifest
	if err := json.Unmarshal(body, &m); err != nil {
		return Manifest{}, fmt.Errorf("parse manifest: %w", err)
	}
	switch {
	case m.Kind != Kind:
		return Manifest{}, fmt.Errorf("this is a %q release, not a server release", m.Kind)
	case m.OS != runtime.GOOS || m.Arch != runtime.GOARCH:
		return Manifest{}, fmt.Errorf("release is for %s/%s, this server is %s/%s", m.OS, m.Arch, runtime.GOOS, runtime.GOARCH)
	case !versionRE.MatchString(m.Version) || !sha256RE.MatchString(m.SHA256) || m.Size <= 0 || m.Size > maxBundleBytes:
		return Manifest{}, errors.New("release manifest has invalid fields")
	}
	return m, nil
}

// Staged is a verified release waiting to be installed.
type Staged struct {
	Manifest Manifest `json:"manifest"`
	Source   string   `json:"source"`
}

// Stage copies a bundle into dir and keeps it only if it matches the signed descriptor.
func Stage(dir string, pub ed25519.PublicKey, desc []byte, bundle io.Reader, source string) (Staged, error) {
	m, err := Verify(pub, desc)
	if err != nil {
		return Staged{}, err
	}
	target := filepath.Join(dir, m.Version)
	if err := os.MkdirAll(target, 0o700); err != nil {
		return Staged{}, err
	}
	tmp, err := os.CreateTemp(target, ".download-*")
	if err != nil {
		return Staged{}, err
	}
	defer os.Remove(tmp.Name())
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(tmp, h), io.LimitReader(bundle, m.Size+1))
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return Staged{}, err
	}
	if n != m.Size || hex.EncodeToString(h.Sum(nil)) != m.SHA256 {
		return Staged{}, errors.New("the bundle does not match the signed checksum")
	}
	if err := os.Rename(tmp.Name(), filepath.Join(target, BundleName())); err != nil {
		return Staged{}, err
	}
	if err := os.WriteFile(filepath.Join(target, DescriptorName()), desc, 0o600); err != nil {
		return Staged{}, err
	}
	return Staged{Manifest: m, Source: source}, nil
}

// OpenStaged re-verifies a staged release, so nothing on disk is trusted later.
func OpenStaged(dir, version string, pub ed25519.PublicKey) (Manifest, string, error) {
	if !versionRE.MatchString(version) {
		return Manifest{}, "", errors.New("invalid version")
	}
	desc, err := os.ReadFile(filepath.Join(dir, version, DescriptorName()))
	if err != nil {
		return Manifest{}, "", fmt.Errorf("release %s is not downloaded", version)
	}
	m, err := Verify(pub, desc)
	if err != nil {
		return Manifest{}, "", err
	}
	if m.Version != version {
		return Manifest{}, "", errors.New("release descriptor does not match its version")
	}
	path := filepath.Join(dir, version, BundleName())
	f, err := os.Open(path)
	if err != nil {
		return Manifest{}, "", err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return Manifest{}, "", err
	}
	if n != m.Size || hex.EncodeToString(h.Sum(nil)) != m.SHA256 {
		return Manifest{}, "", errors.New("the stored bundle does not match the signed checksum")
	}
	return m, path, nil
}

// ListStaged returns the versions that are downloaded and correctly signed.
func ListStaged(dir string, pub ed25519.PublicKey) []Manifest {
	out := []Manifest{}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return out
	}
	for _, e := range entries {
		desc, err := os.ReadFile(filepath.Join(dir, e.Name(), DescriptorName()))
		if err != nil {
			continue
		}
		if m, err := Verify(pub, desc); err == nil && m.Version == e.Name() {
			out = append(out, m)
		}
	}
	return out
}

package main

import (
	"archive/tar"
	"compress/gzip"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/vctr/compute-hub/services/agent/internal/update"
)

const root = "orbit-server/"

// serverManifest is what the control plane's updater verifies.
type serverManifest struct {
	Kind      string    `json:"kind"`
	Version   string    `json:"version"`
	OS        string    `json:"os"`
	Arch      string    `json:"arch"`
	SHA256    string    `json:"sha256"`
	Size      int64     `json:"size"`
	CreatedAt time.Time `json:"created_at"`
}

// eachEntry reads a bundle built by our own build.
func eachEntry(bundle string, fn func(h *tar.Header, r io.Reader) error) error {
	f, err := os.Open(bundle)
	if err != nil {
		return err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	tr := tar.NewReader(gz)
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		if err := fn(h, tr); err != nil {
			return err
		}
	}
}

// seal signs an unsigned server bundle: the agent binaries inside it, then the
// finished bundle. CI and local builds use the same step.
func seal(keyPath, bundle, out, goos, goarch string) error {
	key, err := os.ReadFile(keyPath)
	if err != nil {
		return fmt.Errorf("read signing key (create one with `release keygen`): %w", err)
	}
	seed, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(key)))
	if err != nil || len(seed) != ed25519.SeedSize {
		return errors.New("invalid private key file")
	}
	public := base64.StdEncoding.EncodeToString(ed25519.NewKeyFromSeed(seed).Public().(ed25519.PublicKey))

	agents := update.Manifest{CreatedAt: time.Now().UTC()}
	helpers := update.Manifest{CreatedAt: agents.CreatedAt}
	err = eachEntry(bundle, func(h *tar.Header, r io.Reader) error {
		name := strings.TrimPrefix(h.Name, "./")
		if name == root+"VERSION" {
			b, err := io.ReadAll(io.LimitReader(r, 64))
			agents.Version = strings.TrimSpace(string(b))
			return err
		}
		rel, ok := strings.CutPrefix(name, root+"releases/")
		if !ok || h.Typeflag != tar.TypeReg {
			return nil
		}
		list := &agents
		if inner, ok := strings.CutPrefix(rel, "helper/"); ok {
			rel, list = inner, &helpers
		}
		platform, file := path.Split(rel)
		targetOS, targetArch, ok := strings.Cut(strings.TrimSuffix(platform, "/"), "-")
		if !ok {
			return nil
		}
		sum := sha256.New()
		n, err := io.Copy(sum, r)
		list.Artifacts = append(list.Artifacts, update.Artifact{OS: targetOS, Arch: targetArch, Name: file, SHA256: hex.EncodeToString(sum.Sum(nil)), Size: n})
		return err
	})
	if err != nil {
		return err
	}
	if agents.Version == "" || len(agents.Artifacts) == 0 {
		return errors.New("the bundle has no VERSION file or no agent binaries under releases/")
	}
	helpers.Version = agents.Version
	pub := ed25519.NewKeyFromSeed(seed).Public().(ed25519.PublicKey)
	raw, sig, err := signManifest(agents, string(key), pub, update.Verify)
	if err != nil {
		return err
	}
	added := map[string][]byte{
		root + "releases/manifest.json": raw,
		root + "releases/manifest.sig":  []byte(sig + "\n"),
		root + "update.pub":             []byte(public + "\n"),
	}
	if len(helpers.Artifacts) > 0 {
		raw, sig, err := signManifest(helpers, string(key), pub, update.VerifyHelper)
		if err != nil {
			return err
		}
		added[root+"releases/helper/manifest.json"] = raw
		added[root+"releases/helper/manifest.sig"] = []byte(sig + "\n")
	}

	if err := os.MkdirAll(out, 0o755); err != nil {
		return err
	}
	name := "orbit-server-" + goos + "-" + goarch
	sealed := filepath.Join(out, name+".tar.gz")
	tmp, err := os.CreateTemp(out, ".seal-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	sum := sha256.New()
	count := &counter{w: io.MultiWriter(tmp, sum)}
	gz := gzip.NewWriter(count)
	tw := tar.NewWriter(gz)
	err = eachEntry(bundle, func(h *tar.Header, r io.Reader) error {
		if _, replaced := added[strings.TrimPrefix(h.Name, "./")]; replaced {
			return nil
		}
		if err := tw.WriteHeader(h); err != nil {
			return err
		}
		_, err := io.Copy(tw, r)
		return err
	})
	for _, entry := range slices.Sorted(maps.Keys(added)) {
		if err != nil {
			break
		}
		if err = tw.WriteHeader(&tar.Header{Name: entry, Mode: 0o644, Size: int64(len(added[entry])), ModTime: agents.CreatedAt, Typeflag: tar.TypeReg}); err == nil {
			_, err = tw.Write(added[entry])
		}
	}
	if err := errors.Join(err, tw.Close(), gz.Close(), tmp.Close()); err != nil {
		return err
	}
	if err := os.Rename(tmp.Name(), sealed); err != nil {
		return err
	}

	body, err := json.Marshal(serverManifest{
		Kind: "orbit-server", Version: agents.Version, OS: goos, Arch: goarch,
		SHA256: hex.EncodeToString(sum.Sum(nil)), Size: count.n, CreatedAt: agents.CreatedAt,
	})
	if err != nil {
		return err
	}
	bodySig, err := update.Sign(body, string(key))
	if err != nil {
		return err
	}
	desc, err := json.Marshal(map[string]string{"manifest": base64.StdEncoding.EncodeToString(body), "signature": bodySig})
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(out, name+".release.json"), desc, 0o644); err != nil {
		return err
	}
	fmt.Printf("Signed Orbit %s: %s and %s.release.json\n", agents.Version, sealed, name)
	return nil
}

// signManifest refuses to sign something devices would reject.
func signManifest(m update.Manifest, key string, pub ed25519.PublicKey, verify func(ed25519.PublicKey, []byte, string) (update.Manifest, error)) ([]byte, string, error) {
	raw, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return nil, "", err
	}
	sig, err := update.Sign(raw, key)
	if err == nil {
		_, err = verify(pub, raw, sig)
	}
	return raw, sig, err
}

type counter struct {
	w io.Writer
	n int64
}

func (c *counter) Write(p []byte) (int, error) {
	n, err := c.w.Write(p)
	c.n += int64(n)
	return n, err
}

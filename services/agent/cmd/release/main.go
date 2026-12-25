// Command release creates the signing key and signs agent releases. Run it on
// the machine that builds agents, never on the control plane host.
package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/vctr/compute-hub/services/agent/internal/client"
	"github.com/vctr/compute-hub/services/agent/internal/update"
)

var platforms = []struct{ os, arch string }{
	{"darwin", "arm64"}, {"linux", "amd64"}, {"linux", "arm64"}, {"windows", "amd64"},
}

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func defaultKeyPath() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".config", "compute-hub", "release.key")
}

func run(args []string) error {
	if len(args) == 0 {
		return errors.New("usage: release <keygen|sign|seal> [flags]")
	}
	flags := flag.NewFlagSet(args[0], flag.ContinueOnError)
	keyPath := flags.String("key", defaultKeyPath(), "Private signing key (0600)")
	bin := flags.String("bin", "bin", "Directory with <os>-<arch>/ agent binaries")
	out := flags.String("out", filepath.Join("data", "releases"), "Release directory served by the control plane")
	bundle := flags.String("bundle", "", "Unsigned server bundle (seal)")
	goos := flags.String("os", "linux", "Server OS of the bundle (seal)")
	goarch := flags.String("arch", "amd64", "Server architecture of the bundle (seal)")
	if err := flags.Parse(args[1:]); err != nil {
		return err
	}
	switch args[0] {
	case "keygen":
		return keygen(*keyPath)
	case "sign":
		return sign(*keyPath, *bin, *out)
	case "seal":
		return seal(*keyPath, *bundle, *out, *goos, *goarch)
	}
	return fmt.Errorf("unknown command %q", args[0])
}

func keygen(path string) error {
	public, private, err := update.GenerateKey()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	// O_EXCL: replacing a key would strand every agent that trusts the old one.
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if errors.Is(err, fs.ErrExist) {
		return fmt.Errorf("%s already exists; its public key is in %s.pub", path, path)
	}
	if err != nil {
		return err
	}
	defer f.Close()
	if _, err := f.WriteString(private + "\n"); err != nil {
		return err
	}
	if err := os.WriteFile(path+".pub", []byte(public+"\n"), 0o644); err != nil {
		return err
	}
	fmt.Printf("Private key: %s (keep it, back it up, never copy it to the server)\nPublic key:  %s\n", path, public)
	return nil
}

func sign(keyPath, bin, out string) error {
	key, err := os.ReadFile(keyPath)
	if err != nil {
		return fmt.Errorf("read signing key (create one with `release keygen`): %w", err)
	}
	if err := signFiles(string(key), bin, out, update.BinaryNames); err != nil {
		return err
	}
	// The optional helper has a manifest of its own.
	if err := signFiles(string(key), bin, filepath.Join(out, "helper"), update.HelperNames); err != nil && !errors.Is(err, errNoBinaries) {
		return err
	}
	return nil
}

var errNoBinaries = errors.New("no binaries found")

func signFiles(key, bin, out string, names []string) error {
	m := update.Manifest{Version: client.AgentVersion, CreatedAt: time.Now().UTC()}
	for _, p := range platforms {
		dir := p.os + "-" + p.arch
		for _, name := range names {
			if strings.HasSuffix(name, ".exe") != (p.os == "windows") {
				continue
			}
			data, err := os.ReadFile(filepath.Join(bin, dir, name))
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			if err != nil {
				return err
			}
			if err := os.MkdirAll(filepath.Join(out, dir), 0o755); err != nil {
				return err
			}
			if err := os.WriteFile(filepath.Join(out, dir, name), data, 0o644); err != nil {
				return err
			}
			sum := sha256.Sum256(data)
			m.Artifacts = append(m.Artifacts, update.Artifact{OS: p.os, Arch: p.arch, Name: name, SHA256: hex.EncodeToString(sum[:]), Size: int64(len(data))})
		}
	}
	if len(m.Artifacts) == 0 {
		return fmt.Errorf("%w under %s", errNoBinaries, bin)
	}
	raw, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	sig, err := update.Sign(raw, key)
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(out, "manifest.json"), raw, 0o644); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(out, "manifest.sig"), []byte(sig+"\n"), 0o644); err != nil {
		return err
	}
	fmt.Printf("Signed release %s with %d binaries in %s\n", m.Version, len(m.Artifacts), out)
	return nil
}

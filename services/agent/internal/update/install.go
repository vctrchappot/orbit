package update

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/vctr/compute-hub/services/agent/internal/sysexec"
)

// Source delivers a release. The HTTP implementation talks to the control plane.
type Source interface {
	Manifest(ctx context.Context) (manifest []byte, signature string, err error)
	Download(ctx context.Context, a Artifact, w io.Writer) error
}

// Pending survives the restart between installing and confirming an update.
type Pending struct {
	ActionID   string    `json:"action_id"`
	From       string    `json:"from_version"`
	To         string    `json:"to_version"`
	Files      []string  `json:"files"`
	Attempts   int       `json:"attempts"`
	RolledBack bool      `json:"rolled_back"`
	Reason     string    `json:"reason,omitempty"`
	StartedAt  time.Time `json:"started_at"`
}

type Installer struct {
	Source    Source
	PublicKey ed25519.PublicKey
	Current   string // running version
	Exe       string // path of the running binary, resolved at startup
	OS, Arch  string
	StatePath string
	// Probe runs a staged binary and fails if it cannot execute as the given
	// version. Nil uses the real `version` subcommand.
	Probe func(ctx context.Context, path, version string) error
	// Progress reports what is happening, for the dashboard. May be nil.
	Progress func(message string)
}

func (in Installer) report(format string, args ...any) {
	if in.Progress != nil {
		in.Progress(fmt.Sprintf(format, args...))
	}
}

func backup(target string) string { return target + ".old" }

func staged(target string) string {
	return filepath.Join(filepath.Dir(target), ".update-"+filepath.Base(target))
}

// Install downloads, verifies and swaps in a newer release. The caller restarts.
func (in Installer) Install(ctx context.Context, actionID string) (Pending, error) {
	in.report("Checking the release signature")
	raw, sig, err := in.Source.Manifest(ctx)
	if err != nil {
		return Pending{}, fmt.Errorf("fetch release: %w", err)
	}
	m, err := Verify(in.PublicKey, raw, sig)
	if err != nil {
		return Pending{}, err
	}
	if !Newer(m.Version, in.Current) {
		return Pending{}, fmt.Errorf("release %s is not newer than the running %s", m.Version, in.Current)
	}

	dir, running := filepath.Dir(in.Exe), filepath.Base(in.Exe)
	var todo []Artifact
	hasRunning := false
	for _, a := range m.Artifacts {
		if a.OS != in.OS || a.Arch != in.Arch {
			continue
		}
		// Besides the running binary, only update siblings that are already installed.
		if a.Name != running {
			if _, err := os.Stat(filepath.Join(dir, a.Name)); err != nil {
				continue
			}
		}
		hasRunning = hasRunning || a.Name == running
		todo = append(todo, a)
	}
	if !hasRunning {
		return Pending{}, fmt.Errorf("release %s has no %s for %s/%s", m.Version, running, in.OS, in.Arch)
	}

	p := Pending{ActionID: actionID, From: in.Current, To: m.Version, StartedAt: time.Now().UTC()}
	defer func() {
		for _, a := range todo {
			_ = os.Remove(staged(filepath.Join(dir, a.Name)))
		}
	}()
	for i, a := range todo {
		target := filepath.Join(dir, a.Name)
		in.report("Downloading %s (%d of %d, %d MB)", m.Version, i+1, len(todo), (a.Size+(1<<20)-1)>>20)
		if err := in.fetch(ctx, a, staged(target)); err != nil {
			return Pending{}, err
		}
		p.Files = append(p.Files, target)
	}
	probe := in.Probe
	if probe == nil {
		probe = probeVersion
	}
	in.report("Testing the new version on this device")
	if err := probe(ctx, staged(in.Exe), m.Version); err != nil {
		return Pending{}, fmt.Errorf("new binary does not run on this device: %w", err)
	}

	in.report("Installing and restarting")
	// Record the swap before doing it, so an interrupted one can be undone.
	if err := Save(in.StatePath, p); err != nil {
		return Pending{}, err
	}
	for _, target := range p.Files {
		err := os.Rename(target, backup(target))
		if err == nil {
			err = os.Rename(staged(target), target)
		}
		if err != nil {
			_ = Restore(p)
			_ = os.Remove(in.StatePath)
			return Pending{}, fmt.Errorf("replace %s: %w", filepath.Base(target), err)
		}
	}
	return p, nil
}

// FetchHelper downloads the verified helper for this platform into dir. It gets
// administrator rights, so an old release with known mistakes is refused even
// though its signature is still valid.
func FetchHelper(ctx context.Context, src Source, pub ed25519.PublicKey, goos, goarch, agent, dir string) (path, version string, err error) {
	raw, sig, err := src.Manifest(ctx)
	if err != nil {
		return "", "", fmt.Errorf("fetch the helper: %w", err)
	}
	m, err := VerifyHelper(pub, raw, sig)
	if err != nil {
		return "", "", err
	}
	if Newer(agent, m.Version) {
		return "", "", fmt.Errorf("the server offers helper %s, which is older than this agent (%s); update the server first", m.Version, agent)
	}
	for _, a := range m.Artifacts {
		if a.OS == goos && a.Arch == goarch {
			path = filepath.Join(dir, a.Name)
			return path, m.Version, Installer{Source: src}.fetch(ctx, a, path)
		}
	}
	return "", "", fmt.Errorf("this Orbit release has no helper for %s/%s", goos, goarch)
}

func (in Installer) fetch(ctx context.Context, a Artifact, dest string) error {
	f, err := os.OpenFile(dest, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o700)
	if err != nil {
		return fmt.Errorf("stage download: %w", err)
	}
	h := sha256.New()
	lw := &limitedWriter{w: io.MultiWriter(f, h), left: a.Size}
	err = in.Source.Download(ctx, a, lw)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return fmt.Errorf("download %s: %w", a.Name, err)
	}
	if lw.left != 0 || hex.EncodeToString(h.Sum(nil)) != a.SHA256 {
		return fmt.Errorf("download %s does not match the signed checksum", a.Name)
	}
	return nil
}

type limitedWriter struct {
	w    io.Writer
	left int64
}

func (l *limitedWriter) Write(p []byte) (int, error) {
	if int64(len(p)) > l.left {
		return 0, errors.New("download is larger than the signed size")
	}
	n, err := l.w.Write(p)
	l.left -= int64(n)
	return n, err
}

func probeVersion(ctx context.Context, path, version string) error {
	out, err := sysexec.Output(ctx, 30*time.Second, path, "version")
	if err != nil {
		return err
	}
	// The windowless Windows build may print nothing; a clean exit is enough then.
	if out != "" && !strings.Contains(out, " "+version+" ") {
		return fmt.Errorf("reports %q, expected version %s", out, version)
	}
	return nil
}

// Restore puts the previous binaries back. It is safe to call repeatedly.
func Restore(p Pending) error {
	var errs []error
	for _, target := range p.Files {
		if _, err := os.Stat(backup(target)); err != nil {
			continue
		}
		// A running Windows binary cannot be overwritten, only renamed away.
		_ = os.Remove(target + ".failed")
		_ = os.Rename(target, target+".failed")
		if err := os.Rename(backup(target), target); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// Cleanup removes backups and the state file once the outcome has been reported.
func Cleanup(statePath string, p Pending) {
	for _, target := range p.Files {
		_ = os.Remove(backup(target))
		_ = os.Remove(target + ".failed")
	}
	_ = os.Remove(statePath)
}

func Save(path string, p Pending) error {
	b, err := json.Marshal(p)
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return fmt.Errorf("write update state: %w", err)
	}
	return os.Rename(tmp, path)
}

// Load returns nil when no update is in progress.
func Load(path string) *Pending {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var p Pending
	if json.Unmarshal(b, &p) != nil {
		return nil
	}
	return &p
}

// CanWrite reports whether the binary's directory allows replacing it.
func CanWrite(exe string) bool {
	f, err := os.CreateTemp(filepath.Dir(exe), ".write-check-*")
	if err != nil {
		return false
	}
	f.Close()
	return os.Remove(f.Name()) == nil
}

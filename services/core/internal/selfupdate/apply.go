package selfupdate

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"time"
)

// States of one server update, in order.
const (
	StateRequested  = "requested"
	StateVerifying  = "verifying"
	StateInstalling = "installing"
	StateRestarting = "restarting"
	StateSucceeded  = "succeeded"
	StateRolledBack = "rolled_back"
	StateFailed     = "failed"
)

// Status is written by the updater and read by the control plane.
type Status struct {
	State     string    `json:"state"`
	From      string    `json:"from_version"`
	To        string    `json:"to_version"`
	Message   string    `json:"message"`
	UpdatedAt time.Time `json:"updated_at"`
}

// Busy reports whether an update is still running. A stale status (the updater
// was killed) stops counting after a while.
func (s Status) Busy() bool {
	switch s.State {
	case StateRequested, StateVerifying, StateInstalling, StateRestarting:
		return time.Since(s.UpdatedAt) < 15*time.Minute
	}
	return false
}

func statusPath(dir string) string  { return filepath.Join(dir, "status.json") }
func requestPath(dir string) string { return filepath.Join(dir, "request.json") }

// ReadStatus returns the last update outcome, or a zero value if there was none.
func ReadStatus(dir string) Status {
	var s Status
	if b, err := os.ReadFile(statusPath(dir)); err == nil {
		_ = json.Unmarshal(b, &s)
	}
	return s
}

func writeJSONFile(path string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

type request struct {
	Version string `json:"version"`
	From    string `json:"from_version"`
}

// Request records what the updater unit should install.
func Request(dir, from, to string) error {
	if err := writeJSONFile(requestPath(dir), request{Version: to, From: from}); err != nil {
		return err
	}
	return writeJSONFile(statusPath(dir), Status{State: StateRequested, From: from, To: to, Message: "Waiting for the updater", UpdatedAt: time.Now().UTC()})
}

// Abort marks a request that could not be handed to the updater.
func Abort(dir, message string) {
	s := ReadStatus(dir)
	s.State, s.Message, s.UpdatedAt = StateFailed, message, time.Now().UTC()
	_ = writeJSONFile(statusPath(dir), s)
	_ = os.Remove(requestPath(dir))
}

// Services controls the running Orbit processes.
type Services interface {
	Stop(ctx context.Context) error
	Start(ctx context.Context) error
	// Healthy returns nil once the running control plane reports version.
	Healthy(ctx context.Context, version string) error
}

// Layout tells the updater where things live.
type Layout struct {
	App        string // symlink the services run from, e.g. ~/.local/share/orbit/app
	Versions   string // directory holding one folder per installed version
	Updates    string // staged releases, request and status
	DBPath     string
	ReleaseDir string // agent release served to devices
	PublicKey  ed25519.PublicKey
}

// Apply installs the requested release. Any failure after the switch puts the
// previous program, database and agent release back.
func Apply(ctx context.Context, l Layout, svc Services, logger *slog.Logger) error {
	b, err := os.ReadFile(requestPath(l.Updates))
	if err != nil {
		return errors.New("no update was requested")
	}
	// Consume the request first: a crash must not replay it forever.
	if err := os.Remove(requestPath(l.Updates)); err != nil {
		return err
	}
	var req request
	if err := json.Unmarshal(b, &req); err != nil {
		return err
	}
	status := Status{From: req.From, To: req.Version}
	set := func(state, msg string) {
		status.State, status.Message, status.UpdatedAt = state, msg, time.Now().UTC()
		if err := writeJSONFile(statusPath(l.Updates), status); err != nil {
			logger.Warn("cannot write update status", "error", err)
		}
		logger.Info("server update", "state", state, "message", msg)
	}
	fail := func(err error) error {
		set(StateFailed, err.Error())
		return err
	}

	set(StateVerifying, "Checking the signature and checksum")
	m, bundle, err := OpenStaged(l.Updates, req.Version, l.PublicKey)
	if err != nil {
		return fail(err)
	}
	previous, err := os.Readlink(l.App)
	if err != nil {
		return fail(fmt.Errorf("%s is not a version link; run the installer of this release once", l.App))
	}

	set(StateInstalling, "Unpacking "+m.Version)
	target := filepath.Join(l.Versions, m.Version)
	if target == previous {
		return fail(errors.New("this version is already running"))
	}
	if err := os.MkdirAll(l.Versions, 0o700); err != nil {
		return fail(err)
	}
	staging, err := os.MkdirTemp(l.Versions, ".unpack-*")
	if err != nil {
		return fail(err)
	}
	defer os.RemoveAll(staging)
	if err := extract(bundle, staging); err != nil {
		return fail(fmt.Errorf("unpack: %w", err))
	}
	for _, needed := range []string{"compute-hub-core", "gateway.mjs", filepath.Join("web", "apps", "web", "server.js")} {
		if _, err := os.Stat(filepath.Join(staging, needed)); err != nil {
			return fail(fmt.Errorf("the bundle is incomplete: %s is missing", needed))
		}
	}
	if err := os.RemoveAll(target); err != nil {
		return fail(err)
	}
	if err := os.Rename(staging, target); err != nil {
		return fail(err)
	}

	set(StateRestarting, "Stopping Orbit and backing up the database")
	if err := svc.Stop(ctx); err != nil {
		_ = svc.Start(ctx)
		return fail(fmt.Errorf("stop services: %w", err))
	}
	backup := filepath.Join(l.Updates, "rollback")
	restore := func(cause error) error {
		set(StateRestarting, "Restoring "+req.From)
		_ = svc.Stop(ctx)
		errs := []error{switchLink(l.App, previous), restoreDB(backup, l.DBPath), restoreDir(filepath.Join(backup, "releases"), l.ReleaseDir), svc.Start(ctx)}
		if rerr := errors.Join(errs...); rerr != nil {
			return fail(fmt.Errorf("%v; rollback also failed: %w", cause, rerr))
		}
		if herr := svc.Healthy(ctx, req.From); herr != nil {
			return fail(fmt.Errorf("%v; the restored version is not healthy: %w", cause, herr))
		}
		set(StateRolledBack, "Went back to "+req.From+": "+cause.Error())
		return cause
	}
	// Nothing has changed yet if the backup fails.
	if err := errors.Join(os.RemoveAll(backup), backupDB(l.DBPath, backup), copyDir(l.ReleaseDir, filepath.Join(backup, "releases"))); err != nil {
		_ = svc.Start(ctx)
		return fail(fmt.Errorf("backup: %w", err))
	}
	if err := switchLink(l.App, target); err != nil {
		return restore(err)
	}
	if _, err := os.Stat(filepath.Join(target, "releases", "manifest.json")); err == nil {
		if err := restoreDir(filepath.Join(target, "releases"), l.ReleaseDir); err != nil {
			return restore(fmt.Errorf("publish agent release: %w", err))
		}
	}
	set(StateRestarting, "Starting "+m.Version)
	if err := svc.Start(ctx); err != nil {
		return restore(fmt.Errorf("start %s: %w", m.Version, err))
	}
	if err := svc.Healthy(ctx, m.Version); err != nil {
		return restore(fmt.Errorf("%s did not become healthy: %w", m.Version, err))
	}
	set(StateSucceeded, "Orbit "+m.Version+" is running")
	prune(l.Versions, target, previous)
	prune(l.Updates, filepath.Join(l.Updates, m.Version), backup, filepath.Join(l.Updates, req.From))
	return nil
}

// switchLink replaces a symlink atomically.
func switchLink(link, target string) error {
	tmp := link + ".next"
	_ = os.Remove(tmp)
	if err := os.Symlink(target, tmp); err != nil {
		return err
	}
	return os.Rename(tmp, link)
}

var dbSuffixes = []string{"", "-wal", "-shm"}

// backupDB copies the database while the control plane is stopped.
func backupDB(db, dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	for _, s := range dbSuffixes {
		if err := copyFile(db+s, filepath.Join(dir, "db"+s)); err != nil && !(s != "" && errors.Is(err, fs.ErrNotExist)) {
			return err
		}
	}
	return nil
}

func restoreDB(dir, db string) error {
	if _, err := os.Stat(filepath.Join(dir, "db")); err != nil {
		return err
	}
	for _, s := range dbSuffixes {
		if err := os.Remove(db + s); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		if err := copyFile(filepath.Join(dir, "db"+s), db+s); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return nil
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	info, err := in.Stat()
	if err != nil {
		return err
	}
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, info.Mode().Perm())
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	return err
}

// copyDir copies regular files; a missing source is an empty directory.
func copyDir(src, dst string) error {
	if _, err := os.Stat(src); errors.Is(err, fs.ErrNotExist) {
		return os.MkdirAll(dst, 0o700)
	}
	return filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		if d.IsDir() {
			return os.MkdirAll(filepath.Join(dst, rel), 0o700)
		}
		if !d.Type().IsRegular() {
			return nil
		}
		return copyFile(path, filepath.Join(dst, rel))
	})
}

// restoreDir replaces dst with a copy of src.
func restoreDir(src, dst string) error {
	if err := os.RemoveAll(dst); err != nil {
		return err
	}
	return copyDir(src, dst)
}

// prune removes old version folders, keeping the ones named and unrelated files.
func prune(dir string, keep ...string) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
	for _, e := range entries {
		path := filepath.Join(dir, e.Name())
		if !e.IsDir() || !versionRE.MatchString(e.Name()) {
			continue
		}
		kept := false
		for _, k := range keep {
			kept = kept || k == path
		}
		if !kept {
			_ = os.RemoveAll(path)
		}
	}
}

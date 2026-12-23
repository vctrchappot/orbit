// Package backup makes consistent copies of the control plane database and puts
// one back. The database holds accounts, devices and their token hashes, so a
// restored server keeps its enrolled agents.
package backup

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

// Keep is how many daily copies are retained.
const Keep = 14

const dailyPrefix = "orbit-"

func open(path string) (*sql.DB, error) {
	if _, err := os.Stat(path); err != nil {
		return nil, err
	}
	return sql.Open("sqlite", path+"?_pragma=busy_timeout(10000)")
}

// Create writes a consistent copy of db to out, also while the server runs.
// out must not exist yet.
func Create(ctx context.Context, db, out string) error {
	src, err := open(db)
	if err != nil {
		return fmt.Errorf("open database: %w", err)
	}
	defer src.Close()
	if err := os.MkdirAll(filepath.Dir(out), 0o700); err != nil {
		return err
	}
	// An empty file is a valid target and fixes the permissions up front.
	f, err := os.OpenFile(out, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if _, err := src.ExecContext(ctx, `VACUUM INTO ?`, out); err != nil {
		return fmt.Errorf("copy database: %w", err)
	}
	return nil
}

// Daily writes today's copy into dir, replacing an earlier one from today, and
// drops the oldest daily copies beyond Keep.
func Daily(ctx context.Context, db, dir string, now time.Time) (string, error) {
	out := filepath.Join(dir, dailyPrefix+now.Format("2006-01-02")+".db")
	tmp := out + ".partial"
	if err := remove(tmp); err != nil {
		return "", err
	}
	if err := Create(ctx, db, tmp); err != nil {
		return "", err
	}
	if err := os.Rename(tmp, out); err != nil {
		return "", err
	}
	matches, err := filepath.Glob(filepath.Join(dir, dailyPrefix+"????-??-??.db"))
	if err != nil {
		return out, err
	}
	slices.Sort(matches)
	for len(matches) > Keep {
		if err := remove(matches[0]); err != nil {
			return out, err
		}
		matches = matches[1:]
	}
	return out, nil
}

// Check makes sure a file is an intact Orbit database.
func Check(ctx context.Context, path string) error {
	db, err := open(path)
	if err != nil {
		return err
	}
	defer db.Close()
	var result string
	if err := db.QueryRowContext(ctx, `PRAGMA integrity_check`).Scan(&result); err != nil || result != "ok" {
		return fmt.Errorf("%s is damaged or not a database", filepath.Base(path))
	}
	var n int
	err = db.QueryRowContext(ctx, `SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name IN ('users','devices','schema_migrations')`).Scan(&n)
	if err != nil || n != 3 {
		return errors.New("this is not an Orbit database")
	}
	return nil
}

// Restore replaces db with from. The server must be stopped. The previous
// database is kept beside the backups and its path returned.
func Restore(ctx context.Context, from, db, backupDir string, now time.Time) (string, error) {
	if err := Check(ctx, from); err != nil {
		return "", err
	}
	previous := ""
	if _, err := os.Stat(db); err == nil {
		previous = filepath.Join(backupDir, "before-restore-"+strings.ReplaceAll(now.UTC().Format("20060102-150405.000"), ".", "-")+".db")
		if err := Create(ctx, db, previous); err != nil {
			return "", fmt.Errorf("keep the current database: %w", err)
		}
	}
	tmp := db + ".restoring"
	if err := copyFile(from, tmp); err != nil {
		return previous, err
	}
	// A journal of the old database must not be replayed onto the new one.
	for _, suffix := range []string{"-wal", "-shm"} {
		if err := remove(db + suffix); err != nil {
			return previous, err
		}
	}
	return previous, os.Rename(tmp, db)
}

func remove(path string) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func copyFile(from, to string) error {
	in, err := os.Open(from)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(to, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	if err := out.Sync(); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

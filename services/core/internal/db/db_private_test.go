package db

import (
	"context"
	"database/sql"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestDatabaseIsPrivate(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no such modes")
	}
	path := filepath.Join(t.TempDir(), "data", "hub.db")
	for _, before := range []os.FileMode{0, 0o644} { // a new one, then one of an earlier version
		if before != 0 {
			if err := os.Chmod(path, before); err != nil {
				t.Fatal(err)
			}
		}
		database, err := Open(context.Background(), path, nil)
		if err != nil {
			t.Fatal(err)
		}
		files, _ := filepath.Glob(path + "*")
		for _, f := range files {
			if info, err := os.Stat(f); err != nil || info.Mode().Perm() != 0o600 {
				t.Errorf("%s: %v %v", filepath.Base(f), info.Mode(), err)
			}
		}
		_ = database.Close()
	}
}

// An installation that grew over time keeps its audit log and its workloads when
// the Service API comes, and its rows belong to people.
func TestServiceAPIKeepsWhatWasThere(t *testing.T) {
	ctx, path := t.Context(), filepath.Join(t.TempDir(), "hub.db")
	old, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	old.SetMaxOpenConns(1)
	do := func(query string, args ...any) {
		t.Helper()
		if _, err := old.ExecContext(ctx, query, args...); err != nil {
			t.Fatalf("%s: %v", query, err)
		}
	}
	do(`CREATE TABLE schema_migrations (version TEXT PRIMARY KEY, applied_at TEXT NOT NULL)`)
	files, _ := fs.Glob(migrationsFS, "migrations/*.sql")
	for _, f := range files {
		name := filepath.Base(f)
		if name >= "0019" {
			break
		}
		raw, err := fs.ReadFile(migrationsFS, f)
		if err != nil {
			t.Fatal(err)
		}
		do(string(raw))
		do(`INSERT INTO schema_migrations VALUES (?, 'x')`, name)
	}
	do(`INSERT INTO devices (id, name, slug, created_at, updated_at) VALUES ('dev_1', 'server', 'server', 'x', 'x')`)
	do(`INSERT INTO workloads (id, device_id, name, wanted, containers_json, created_at, updated_at) VALUES ('wl_a', 'dev_1', 'A', 'running', '[]', 'x', 'x'), ('wl_b', 'dev_1', 'B', 'running', '[]', 'x', 'x')`)
	do(`INSERT INTO audit_logs (id, actor_type, actor_email, action, outcome, details_json, created_at) VALUES (41, 'user', 'a@example.com', 'old.entry', 'success', '{"a":1}', 'then')`)
	_ = old.Close()

	database, err := Open(ctx, path, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	var n int
	var email, details string
	if err := database.QueryRow(`SELECT count(*) FROM workloads WHERE service_account_id IS NULL AND reference = ''`).Scan(&n); err != nil || n != 2 {
		t.Errorf("%d workloads, %v", n, err)
	}
	if err := database.QueryRow(`SELECT actor_email, details_json FROM audit_logs WHERE id = 41 AND created_at = 'then' AND service_account_id IS NULL`).Scan(&email, &details); err != nil || email != "a@example.com" || details != `{"a":1}` {
		t.Error(email, details, err)
	}
	res, err := database.Exec(`INSERT INTO audit_logs (actor_type, action, outcome, created_at) VALUES ('service', 'new', 'success', 'x')`)
	if err != nil {
		t.Fatal(err)
	}
	if id, _ := res.LastInsertId(); id != 42 {
		t.Errorf("the next entry has the number %d; cursors of the events rely on 42", id)
	}
	if err := database.QueryRow(`SELECT enabled FROM service_api`).Scan(&n); err != nil || n != 0 {
		t.Error("the Service API is on by itself", err)
	}
}

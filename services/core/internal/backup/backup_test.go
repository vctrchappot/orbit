package backup

import (
	"context"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/vctr/compute-hub/services/core/internal/db"
)

func TestDailyAndRestore(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	path, backups := filepath.Join(dir, "live.db"), filepath.Join(dir, "backups")
	live, err := db.Open(ctx, path, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	defer live.Close()
	exec := func(q string) {
		if _, err := live.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	exec(`CREATE TABLE marker (v TEXT)`)
	exec(`INSERT INTO marker VALUES ('before')`)

	day := time.Date(2026, 12, 1, 3, 0, 0, 0, time.UTC)
	var first string
	for i := range Keep + 3 {
		out, err := Daily(ctx, path, backups, day.AddDate(0, 0, i))
		if err != nil {
			t.Fatal(err)
		}
		if i == Keep+2 {
			first = out
		}
	}
	// A second run on the same day replaces that day's copy.
	if _, err := Daily(ctx, path, backups, day.AddDate(0, 0, Keep+2)); err != nil {
		t.Fatal(err)
	}
	if m, _ := filepath.Glob(filepath.Join(backups, "orbit-*.db")); len(m) != Keep {
		t.Fatalf("kept %d copies", len(m))
	}
	if st, err := os.Stat(first); err != nil || (st.Mode().Perm()&0o077 != 0 && os.PathSeparator == '/') {
		t.Fatalf("backup permissions: %v %v", st.Mode(), err)
	}

	exec(`UPDATE marker SET v = 'after'`)
	_ = live.Close()

	junk := filepath.Join(dir, "junk.db")
	_ = os.WriteFile(junk, []byte("not a database"), 0o600)
	if _, err := Restore(ctx, junk, path, backups, day); err == nil {
		t.Fatal("restored junk")
	}
	previous, err := Restore(ctx, first, path, backups, day)
	if err != nil {
		t.Fatal(err)
	}
	read := func(p string) (v string) {
		d, err := open(p)
		if err != nil {
			t.Fatal(err)
		}
		defer d.Close()
		if err := d.QueryRow(`SELECT v FROM marker`).Scan(&v); err != nil {
			t.Fatal(err)
		}
		return v
	}
	if read(path) != "before" || read(previous) != "after" {
		t.Fatalf("live %q, previous %q", read(path), read(previous))
	}
}

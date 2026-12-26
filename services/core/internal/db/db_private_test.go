package db

import (
	"context"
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

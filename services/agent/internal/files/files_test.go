package files

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"
)

func TestBrowserAllowlistAndTraversalProtection(t *testing.T) {
	rootDir := t.TempDir()
	outsideDir := t.TempDir()

	if err := os.WriteFile(filepath.Join(rootDir, "hello.txt"), []byte("hello compute hub\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(rootDir, "sub"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(rootDir, "sub", "app.log"), []byte("line 1\nline 2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outsideDir, "secret.txt"), []byte("top-secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	// Symlink escaping root must be blocked.
	_ = os.Symlink(filepath.Join(outsideDir, "secret.txt"), filepath.Join(rootDir, "escape.txt"))

	b := NewBrowser([]string{rootDir}, false)
	roots := b.Roots()
	if len(roots) != 1 {
		t.Fatalf("expected 1 root, got %d", len(roots))
	}
	if !roots[0].ReadOnly {
		t.Fatal("expected root read_only by default")
	}

	// List root: symlink escape should be filtered out, sub dir comes first.
	list := b.Handle(Request{Op: "list", RootID: roots[0].ID, RelPath: ""})
	if !list.OK {
		t.Fatalf("list failed: %s", list.Error)
	}
	if len(list.Entries) != 2 || list.Entries[0].Name != "sub" || !list.Entries[0].IsDir || list.Entries[1].Name != "hello.txt" {
		t.Fatalf("unexpected entries: %+v", list.Entries)
	}

	// Direct traversal must fail.
	for _, bad := range []string{"../secret.txt", "../../etc/passwd", "/etc/passwd", "escape.txt"} {
		resp := b.Handle(Request{Op: "read", RootID: roots[0].ID, RelPath: bad})
		if resp.OK {
			t.Fatalf("expected path %q to be rejected", bad)
		}
	}

	// Valid read returns content + SHA-256 + text flag.
	read := b.Handle(Request{Op: "read", RootID: roots[0].ID, RelPath: "sub/app.log"})
	if !read.OK || !read.IsText || read.Size != 14 {
		t.Fatalf("unexpected read response: %+v", read)
	}
	raw, err := base64.StdEncoding.DecodeString(read.DataBase64)
	if err != nil || string(raw) != "line 1\nline 2\n" {
		t.Fatalf("unexpected decoded content: %q err=%v", string(raw), err)
	}
	sum := sha256.Sum256(raw)
	if read.SHA256 != hex.EncodeToString(sum[:]) {
		t.Fatalf("checksum mismatch: got %s", read.SHA256)
	}

	// Write must fail when allowWrite=false.
	wDenied := b.Handle(Request{
		Op:         "write",
		RootID:     roots[0].ID,
		RelPath:    "new.txt",
		DataBase64: base64.StdEncoding.EncodeToString([]byte("data")),
	})
	if wDenied.OK || wDenied.ErrorCode != "write_disabled" {
		t.Fatalf("expected write_disabled, got %+v", wDenied)
	}
}

func TestBrowserWriteOptInAndChecksum(t *testing.T) {
	rootDir := t.TempDir()
	b := NewBrowser([]string{rootDir}, true)
	rootID := b.Roots()[0].ID

	payload := []byte("uploaded content")
	sum := sha256.Sum256(payload)
	shaHex := hex.EncodeToString(sum[:])
	b64 := base64.StdEncoding.EncodeToString(payload)

	// Bad checksum rejected.
	bad := b.Handle(Request{Op: "write", RootID: rootID, RelPath: "test.txt", DataBase64: b64, ExpectedSHA: "0000"})
	if bad.OK || bad.ErrorCode != "checksum_mismatch" {
		t.Fatalf("expected checksum_mismatch, got %+v", bad)
	}

	// Valid write succeeds.
	ok := b.Handle(Request{Op: "write", RootID: rootID, RelPath: "test.txt", DataBase64: b64, ExpectedSHA: shaHex})
	if !ok.OK || ok.SHA256 != shaHex {
		t.Fatalf("expected write ok, got %+v", ok)
	}

	// Overwrite without confirm fails, with overwrite=true succeeds.
	noOv := b.Handle(Request{Op: "write", RootID: rootID, RelPath: "test.txt", DataBase64: b64, Overwrite: false})
	if noOv.OK || noOv.ErrorCode != "already_exists" {
		t.Fatalf("expected already_exists, got %+v", noOv)
	}
	yesOv := b.Handle(Request{Op: "write", RootID: rootID, RelPath: "test.txt", DataBase64: b64, Overwrite: true})
	if !yesOv.OK {
		t.Fatalf("expected overwrite ok, got %+v", yesOv)
	}
}

func TestPrivateFoldersStayClosed(t *testing.T) {
	home := t.TempDir()
	own := filepath.Join(home, ".config", "compute-hub")
	for _, dir := range []string{own, filepath.Join(home, ".ssh"), filepath.Join(home, "docs")} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "file"), []byte("secret"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	_ = os.Symlink(own, filepath.Join(home, "docs", "link")) // not everywhere on Windows
	b := NewBrowser([]string{home}, true, own)
	for path, open := range map[string]bool{"docs": true, ".config": true, ".ssh": false, ".config/compute-hub": false, "docs/link": false, ".SSH": false} {
		if got := b.Handle(Request{Op: "list", RootID: "root_1", RelPath: path}).OK; got != open {
			t.Errorf("list %s: %v", path, got)
		}
		file := path + "/file"
		if path == ".config" {
			continue
		}
		if f, _, err := b.OpenRead("root_1", file); (err == nil) != open {
			t.Errorf("read %s: %v", file, err)
		} else if err == nil {
			f.Close()
		}
		if got := b.Handle(Request{Op: "read", RootID: "root_1", RelPath: file}).OK; got != open {
			t.Errorf("preview %s: %v", file, got)
		}
		if u, err := b.Create("root_1", path+"/new", false); (err == nil) != open {
			t.Errorf("upload to %s: %v", path, err)
		} else if err == nil {
			u.Abort()
		}
		if got := b.Handle(Request{Op: "write", RootID: "root_1", RelPath: path + "/new2", DataBase64: "eA=="}).OK; got != open {
			t.Errorf("write to %s: %v", path, got)
		}
	}
	// A configuration somewhere else closes itself, not the folder around it.
	b = NewBrowser([]string{home}, true, filepath.Join(home, "agent.json"))
	for name, open := range map[string]bool{"agent.json": false, "AGENT.JSON": false, "agent.json.update.json": false, "notes.txt": true} {
		if u, err := b.Create("root_1", name, true); (err == nil) != open {
			t.Errorf("upload %s: %v", name, err)
		} else if err == nil {
			u.Abort()
		}
		if got := b.Handle(Request{Op: "write", RootID: "root_1", RelPath: name, DataBase64: "eA==", Overwrite: true}).OK; got != open {
			t.Errorf("write %s: %v", name, got)
		}
		_ = os.WriteFile(filepath.Join(home, name), []byte("x"), 0o600)
		if got := b.Handle(Request{Op: "read", RootID: "root_1", RelPath: name}).OK; got != open {
			t.Errorf("read %s: %v", name, got)
		}
	}
	// Sharing the folder with the token itself is refused too, one for SSH is a choice.
	if NewBrowser([]string{own}, false, own).Handle(Request{Op: "list", RootID: "root_1"}).OK {
		t.Error("the agent's own folder is shared")
	}
	if !NewBrowser([]string{filepath.Join(home, ".ssh")}, false, own).Handle(Request{Op: "list", RootID: "root_1"}).OK {
		t.Error("a folder that the owner chose is closed")
	}
}

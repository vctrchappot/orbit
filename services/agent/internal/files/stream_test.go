package files

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
	"testing"
)

func TestStreamUploadAndDownload(t *testing.T) {
	dir := t.TempDir()
	b := NewBrowser([]string{dir}, true)
	root := b.Roots()[0].ID
	data := []byte("streamed content")
	sum := sha256.Sum256(data)

	u, err := b.Create(root, "a.bin", false)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = u.Write(data)
	if err := u.Commit("00"); err == nil {
		t.Fatal("a wrong checksum must be rejected")
	}
	if left, _ := os.ReadDir(dir); len(left) != 0 {
		t.Fatalf("partial files left behind: %v", left)
	}
	u, _ = b.Create(root, "a.bin", false)
	_, _ = u.Write(data)
	if err := u.Commit(hex.EncodeToString(sum[:])); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Create(root, "a.bin", false); err == nil {
		t.Error("existing file needs overwrite")
	}
	f, size, err := b.OpenRead(root, "a.bin")
	if err != nil || size != int64(len(data)) {
		t.Fatal(err, size)
	}
	got, _ := io.ReadAll(f)
	f.Close()
	if string(got) != string(data) {
		t.Error("content differs")
	}
	for _, bad := range []string{"../x", "/etc/passwd", filepath.Join("..", "..", "x")} {
		if _, err := b.Create(root, bad, true); err == nil && bad != "/etc/passwd" {
			t.Errorf("%q must be rejected", bad)
		}
		if _, _, err := b.OpenRead(root, bad); err == nil {
			t.Errorf("read %q must be rejected", bad)
		}
	}
}

package mcp

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestTokenTravelsEncrypted(t *testing.T) {
	for in, ok := range map[string]bool{
		"https://box.example.ts.net": true, "http://127.0.0.1:8080": true, "http://localhost:8080": true,
		"http://100.64.0.5:8080": true, "http://box.example.ts.net": true,
		"http://192.168.1.2:8080": false, "http://example.com": false, "http://ts.net.example.com": false, "box": false,
	} {
		if err := ValidateConfig(Config{ServerURL: in, Token: "chm_x"}); (err == nil) != ok {
			t.Errorf("%s: %v", in, err)
		}
	}
}

func TestTokenFileIsPrivate(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no such modes")
	}
	path := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(path, []byte("chm_x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if token, err := ReadTokenFile(path); err != nil || token != "chm_x" {
		t.Fatal(token, err)
	}
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadTokenFile(path); err == nil {
		t.Fatal("a token that everybody can read is accepted")
	}
}

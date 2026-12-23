package selfupdate

import (
	"archive/tar"
	"compress/gzip"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestVerifyRejectsAnythingNotSignedForThisServer(t *testing.T) {
	pub, priv, _ := ed25519.GenerateKey(nil)
	_, other, _ := ed25519.GenerateKey(nil)
	good := Manifest{Kind: Kind, Version: "1.2.3", OS: runtime.GOOS, Arch: runtime.GOARCH, Size: 1,
		SHA256: "0000000000000000000000000000000000000000000000000000000000000000"}
	sign := func(m Manifest, key ed25519.PrivateKey) []byte {
		body, _ := json.Marshal(m)
		raw, _ := json.Marshal(descriptor{Manifest: base64.StdEncoding.EncodeToString(body), Signature: base64.StdEncoding.EncodeToString(ed25519.Sign(key, body))})
		return raw
	}
	if _, err := Verify(pub, sign(good, priv)); err != nil {
		t.Fatalf("valid release refused: %v", err)
	}
	agent, traversal, arch := good, good, good
	agent.Kind, traversal.Version, arch.Arch = "agent", "../1.2.3", "mips"
	for name, raw := range map[string][]byte{
		"other key": sign(good, other), "agent release": sign(agent, priv),
		"odd version": sign(traversal, priv), "other platform": sign(arch, priv), "garbage": []byte("{}"),
	} {
		if _, err := Verify(pub, raw); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestExtractStaysInsideTheDestination(t *testing.T) {
	cases := map[string][]*tar.Header{
		"parent path":    {{Name: "orbit-server/../../evil", Typeflag: tar.TypeReg}},
		"other root":     {{Name: "evil", Typeflag: tar.TypeReg}},
		"absolute link":  {{Name: "orbit-server/l", Typeflag: tar.TypeSymlink, Linkname: "/etc"}},
		"escaping link":  {{Name: "orbit-server/l", Typeflag: tar.TypeSymlink, Linkname: "../x"}},
		"device or fifo": {{Name: "orbit-server/f", Typeflag: tar.TypeFifo}},
	}
	for name, headers := range cases {
		path := filepath.Join(t.TempDir(), "b.tar.gz")
		f, err := os.Create(path)
		if err != nil {
			t.Fatal(err)
		}
		gz := gzip.NewWriter(f)
		tw := tar.NewWriter(gz)
		for _, h := range headers {
			if err := tw.WriteHeader(h); err != nil {
				t.Fatal(err)
			}
		}
		tw.Close()
		gz.Close()
		f.Close()
		if err := extract(path, t.TempDir()); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

package update

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type fakeSource struct {
	manifest []byte
	sig      string
	body     []byte
}

func (f fakeSource) Manifest(context.Context) ([]byte, string, error) { return f.manifest, f.sig, nil }
func (f fakeSource) Download(_ context.Context, _ Artifact, w io.Writer) error {
	_, err := w.Write(f.body)
	return err
}

func TestNewer(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want bool
	}{
		{"0.5.1", "0.5.0", true}, {"0.10.0", "0.9.9", true}, {"1.0.0", "0.99.0", true},
		{"0.5.0", "0.5.0", false}, {"0.4.0", "0.5.0", false}, {"junk", "0.5.0", false},
	} {
		if got := Newer(c.a, c.b); got != c.want {
			t.Errorf("Newer(%q,%q)=%v", c.a, c.b, got)
		}
	}
}

func TestInstallVerifiesAndRestores(t *testing.T) {
	pubText, priv, err := GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	pub, _ := ParsePublicKey(pubText)
	otherPub, otherPriv, _ := GenerateKey()
	_ = otherPub

	body := []byte("new binary")
	sum := sha256.Sum256(body)
	release := func(version, name, key string, content []byte) fakeSource {
		m, _ := json.Marshal(Manifest{Version: version, Artifacts: []Artifact{
			{OS: "linux", Arch: "amd64", Name: name, SHA256: hex.EncodeToString(sum[:]), Size: int64(len(body))},
		}})
		sig, _ := Sign(m, key)
		return fakeSource{manifest: m, sig: sig, body: content}
	}
	good := release("0.6.0", "compute-hub-agent", priv, body)
	ok := func(context.Context, string, string) error { return nil }

	cases := []struct {
		name  string
		src   fakeSource
		probe func(context.Context, string, string) error
		fails bool
	}{
		{"valid", good, ok, false},
		{"foreign key", release("0.6.0", "compute-hub-agent", otherPriv, body), ok, true},
		{"downgrade", release("0.4.0", "compute-hub-agent", priv, body), ok, true},
		{"path in name", release("0.6.0", "../compute-hub-agent", priv, body), ok, true},
		{"tampered content", release("0.6.0", "compute-hub-agent", priv, []byte("evil bytes")), ok, true},
		{"oversized", release("0.6.0", "compute-hub-agent", priv, append(body, 'x')), ok, true},
		{"does not run", good, func(context.Context, string, string) error { return errors.New("boom") }, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			exe := filepath.Join(dir, "compute-hub-agent")
			if err := os.WriteFile(exe, []byte("old binary"), 0o700); err != nil {
				t.Fatal(err)
			}
			state := filepath.Join(dir, "state.json")
			in := Installer{Source: c.src, PublicKey: pub, Current: "0.5.0", Exe: exe, OS: "linux", Arch: "amd64", StatePath: state, Probe: c.probe}
			p, err := in.Install(context.Background(), "act_1")
			got, _ := os.ReadFile(exe)
			if c.fails {
				if err == nil || string(got) != "old binary" || Load(state) != nil {
					t.Fatalf("err=%v content=%q: binary must be untouched", err, got)
				}
				return
			}
			if err != nil || string(got) != "new binary" || Load(state) == nil {
				t.Fatalf("install failed: %v %q", err, got)
			}
			if err := Restore(p); err != nil {
				t.Fatal(err)
			}
			if got, _ := os.ReadFile(exe); string(got) != "old binary" {
				t.Fatalf("restore left %q", got)
			}
			Cleanup(state, p)
			if entries, _ := os.ReadDir(dir); len(entries) != 1 {
				t.Fatalf("leftover files: %v", entries)
			}
		})
	}
}

func TestOldHelperIsRefused(t *testing.T) {
	pub, key, _ := ed25519.GenerateKey(nil)
	raw := []byte(`{"version":"1.2.0","artifacts":[{"os":"linux","arch":"amd64","name":"orbit-helper","size":1,"sha256":"` + strings.Repeat("0", 64) + `"}]}`)
	src := fakeSource{manifest: raw, sig: base64.StdEncoding.EncodeToString(ed25519.Sign(key, raw))}
	_, _, err := FetchHelper(context.Background(), src, pub, "linux", "amd64", "1.3.0", t.TempDir())
	if err == nil || !strings.Contains(err.Error(), "older") {
		t.Fatal(err)
	}
}

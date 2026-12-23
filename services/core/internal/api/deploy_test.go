package api

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/vctr/compute-hub/services/core/internal/model"
	"github.com/vctr/compute-hub/services/core/internal/selfupdate"
)

func TestAutomaticDeployment(t *testing.T) {
	ts, client, _, st := newTestServer(t)
	loginAsOwner(t, ts, client)

	pub, priv, _ := ed25519.GenerateKey(nil)
	bundle := []byte("bundle")
	sum := sha256.Sum256(bundle)
	body, _ := json.Marshal(selfupdate.Manifest{Kind: selfupdate.Kind, Version: "9.0.0", OS: runtime.GOOS,
		Arch: runtime.GOARCH, SHA256: hex.EncodeToString(sum[:]), Size: int64(len(bundle))})
	desc, _ := json.Marshal(map[string]string{"manifest": base64.StdEncoding.EncodeToString(body),
		"signature": base64.StdEncoding.EncodeToString(ed25519.Sign(priv, body))})
	var gh *httptest.Server
	gh = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/bundle":
			_, _ = w.Write(bundle)
		case "/desc":
			_, _ = w.Write(desc)
		default:
			_ = json.NewEncoder(w).Encode([]map[string]any{{"tag_name": "v9.0.0", "assets": []map[string]any{
				{"name": selfupdate.BundleName(), "url": gh.URL + "/bundle"},
				{"name": selfupdate.DescriptorName(), "url": gh.URL + "/desc"},
			}}})
		}
	}))
	t.Cleanup(gh.Close)

	dir := t.TempDir()
	testServer.cfg.UpdatesDir, testServer.cfg.GitHubAPI = dir, gh.URL
	testServer.cfg.UpdateKeyPath = filepath.Join(dir, "update.pub")
	testServer.cfg.UpdaterUnit, testServer.cfg.Version = "orbit-updater.service", "0.7.0"
	if err := os.WriteFile(testServer.cfg.UpdateKeyPath, []byte(base64.StdEncoding.EncodeToString(pub)), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := selfupdate.SaveSource(dir, selfupdate.Source{Repo: "me/orbit"}); err != nil {
		t.Fatal(err)
	}
	started := 0
	testServer.startUpdater = func(context.Context, string) error { started++; return nil }
	ctx := context.Background()

	testServer.deployNewest(ctx)
	if started != 0 {
		t.Fatal("automatic deployment must be off by default")
	}
	policy := ts.URL + "/api/v1/system/updates/policy"
	if code := putJSON(t, client, policy, map[string]any{"auto_install": true, "password": "nope"}); code != http.StatusForbidden {
		t.Fatalf("wrong password: %d", code)
	}
	if code := putJSON(t, client, policy, map[string]any{"auto_install": true, "password": "a-very-strong-password-123"}); code != http.StatusOK {
		t.Fatalf("policy: %d", code)
	}

	// A running CI job postpones it.
	box := enrollAndConnect(t, ts, client, "builder", map[string]any{})
	if err := st.CreateCIRunner(ctx, model.CIRunner{Name: "orbit-000000000001", DeviceID: box.deviceID, Status: "running", Labels: []string{"orbit"}}); err != nil {
		t.Fatal(err)
	}
	testServer.deployNewest(ctx)
	if started != 0 {
		t.Fatal("deployed during a CI job")
	}
	if _, err := st.SetCIRunner(ctx, "orbit-000000000001", "done", ""); err != nil {
		t.Fatal(err)
	}
	testServer.deployNewest(ctx)
	if started != 1 {
		t.Fatalf("not deployed: %+v", selfupdate.ReadStatus(dir))
	}
	// Not again while it runs, and never again after it was rolled back.
	testServer.deployNewest(ctx)
	selfupdate.Abort(dir, "health check failed")
	testServer.deployNewest(ctx)
	if started != 1 {
		t.Fatalf("started %d times: %+v", started, selfupdate.ReadStatus(dir))
	}
}

package api

import (
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestInstallScriptAndDownload(t *testing.T) {
	ts, client, _, _ := newTestServer(t)

	resp, err := client.Get(ts.URL + "/api/v1/agent/install/macos")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), "--full-access") {
		t.Fatalf("install script: %d", resp.StatusCode)
	}

	manifest := `{"version":"9.9.9","artifacts":[{"os":"linux","arch":"amd64","name":"compute-hub-agent"}]}`
	for path, content := range map[string]string{"manifest.json": manifest, "manifest.sig": "sig", "linux-amd64/compute-hub-agent": "BINARY"} {
		full := filepath.Join(testReleaseDir, path)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	postJSON(t, client, ts.URL+"/api/v1/auth/setup", map[string]string{
		"setup_token": "setup-token-123", "email": "owner@example.com", "name": "Owner", "password": "a-very-strong-password-123",
	}).Body.Close()
	created := postJSON(t, client, ts.URL+"/api/v1/enrollment-tokens", map[string]any{"label": "t"})
	var issued struct {
		Token string `json:"token"`
	}
	err = json.NewDecoder(created.Body).Decode(&issued)
	created.Body.Close()
	if err != nil || issued.Token == "" {
		t.Fatalf("enrollment token: %d %v", created.StatusCode, err)
	}
	token := issued.Token

	get := func(bearer, path string) (int, string) {
		req, _ := http.NewRequest(http.MethodGet, ts.URL+"/api/v1/agent/install/files/"+path, nil)
		req.Header.Set("Authorization", "Bearer "+bearer)
		res, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		return res.StatusCode, string(b)
	}

	for _, tc := range []struct {
		name, token, path string
		want              int
	}{
		{"valid", token, "linux-amd64/compute-hub-agent", http.StatusOK},
		{"downloading does not consume", token, "linux-amd64/compute-hub-agent", http.StatusOK},
		{"wrong token", "che_nope", "linux-amd64/compute-hub-agent", http.StatusUnauthorized},
		{"unlisted file", token, "linux-amd64/manifest.json", http.StatusNotFound},
	} {
		if code, got := get(tc.token, tc.path); code != tc.want || (code == http.StatusOK && got != "BINARY") {
			t.Errorf("%s: got %d %q", tc.name, code, got)
		}
	}
}

package api

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func publishRelease(t *testing.T, version string) {
	t.Helper()
	dir := testReleaseDir
	if err := os.MkdirAll(filepath.Join(dir, "linux-amd64"), 0o755); err != nil {
		t.Fatal(err)
	}
	manifest := `{"version":"` + version + `","artifacts":[{"os":"linux","arch":"amd64","name":"compute-hub-agent"}]}`
	for path, content := range map[string]string{
		"manifest.json":                 manifest,
		"manifest.sig":                  "c2ln",
		"linux-amd64/compute-hub-agent": "binary",
		"linux-amd64/secret":            "not listed",
	} {
		if err := os.WriteFile(filepath.Join(dir, path), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func TestAgentUpdateFlow(t *testing.T) {
	ts, client, _, st := newTestServer(t)
	loginAsOwner(t, ts, client)
	agent := enrollAndConnect(t, ts, client, "updatable", map[string]any{"actions": []string{"ping_agent", "update_agent"}})
	plain := enrollAndConnect(t, ts, client, "plain", map[string]any{"actions": []string{"ping_agent"}})

	act := func(c *http.Client, device string, body map[string]any, bearer string) (int, string) {
		t.Helper()
		b, _ := json.Marshal(body)
		req, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/v1/devices/"+device+"/actions", bytes.NewReader(b))
		req.Header.Set("Content-Type", "application/json")
		if bearer != "" {
			req.Header.Set("Authorization", "Bearer "+bearer)
		}
		resp, err := c.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		out, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(out)
	}
	update := map[string]any{"action_type": "update_agent", "confirm": true}

	if code, body := act(client, agent.deviceID, update, ""); code != http.StatusConflict {
		t.Fatalf("without a release: %d %s", code, body)
	}
	publishRelease(t, "0.6.0")

	if code, _ := act(client, agent.deviceID, map[string]any{"action_type": "update_agent"}, ""); code != http.StatusBadRequest {
		t.Fatalf("unconfirmed update: %d", code)
	}
	if code, _ := act(client, plain.deviceID, update, ""); code != http.StatusConflict {
		t.Fatalf("agent without opt-in: %d", code)
	}

	// An API token with write:actions still cannot install software.
	tokResp := postJSON(t, client, ts.URL+"/api/v1/api-tokens", map[string]any{"name": "bot", "scopes": []string{"write:actions"}, "role": "admin", "password": ownerPassword})
	var tok struct {
		Secret string `json:"token"`
	}
	_ = json.NewDecoder(tokResp.Body).Decode(&tok)
	tokResp.Body.Close()
	if tok.Secret == "" {
		t.Fatalf("no api token issued: %d", tokResp.StatusCode)
	}
	if code, body := act(&http.Client{}, agent.deviceID, update, tok.Secret); code != http.StatusForbidden {
		t.Fatalf("api token update: %d %s", code, body)
	}

	code, body := act(client, agent.deviceID, update, "")
	if code != http.StatusAccepted {
		t.Fatalf("update: %d %s", code, body)
	}
	var created struct {
		Action struct {
			ID string `json:"id"`
		} `json:"action"`
	}
	_ = json.Unmarshal([]byte(body), &created)
	if code, _ := act(client, agent.deviceID, update, ""); code != http.StatusConflict {
		t.Fatalf("second concurrent update: %d", code)
	}

	// A hung update expires instead of blocking the device forever.
	ids, err := st.ExpireActions(context.Background(), "update_agent", time.Now().Add(time.Minute), "expired")
	if err != nil || len(ids) != 1 || ids[0] != created.Action.ID {
		t.Fatalf("expire: %v %v", ids, err)
	}
	if code, _ := act(client, agent.deviceID, update, ""); code != http.StatusAccepted {
		t.Fatalf("update after expiry: %d", code)
	}
}

func TestAgentReleaseFilesNeedAgentToken(t *testing.T) {
	ts, client, _, _ := newTestServer(t)
	loginAsOwner(t, ts, client)
	publishRelease(t, "0.6.0")

	tokResp := postJSON(t, client, ts.URL+"/api/v1/enrollment-tokens", map[string]any{"label": "dl", "expires_in_minutes": 5})
	var tok struct {
		Token string `json:"token"`
	}
	_ = json.NewDecoder(tokResp.Body).Decode(&tok)
	tokResp.Body.Close()
	enr := postJSON(t, &http.Client{}, ts.URL+"/api/v1/agent/enroll", map[string]any{"token": tok.Token, "device_name": "dl", "hostname": "dl", "os": "linux", "arch": "amd64"})
	var cred struct {
		AgentToken string `json:"agent_token"`
	}
	_ = json.NewDecoder(enr.Body).Decode(&cred)
	enr.Body.Close()

	get := func(c *http.Client, path, bearer string) int {
		t.Helper()
		req, _ := http.NewRequest(http.MethodGet, ts.URL+path, nil)
		if bearer != "" {
			req.Header.Set("Authorization", "Bearer "+bearer)
		}
		resp, err := c.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	const file = "/api/v1/agent/releases/files/linux-amd64/compute-hub-agent"
	if got := get(client, file, ""); got != http.StatusUnauthorized {
		t.Errorf("session cookie must not download agent files: %d", got)
	}
	if got := get(&http.Client{}, file, cred.AgentToken); got != http.StatusOK {
		t.Errorf("agent download: %d", got)
	}
	if got := get(&http.Client{}, "/api/v1/agent/releases/manifest", cred.AgentToken); got != http.StatusOK {
		t.Errorf("manifest: %d", got)
	}
	for _, p := range []string{"linux-amd64/secret", "linux-amd64/..%2Fmanifest.json", "..%2F../compute-hub-agent"} {
		if got := get(&http.Client{}, "/api/v1/agent/releases/files/"+p, cred.AgentToken); got == http.StatusOK {
			t.Errorf("%s must not be served", p)
		}
	}
}

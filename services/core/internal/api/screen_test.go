package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/coder/websocket"
	"github.com/vctr/compute-hub/services/core/internal/model"
	"github.com/vctr/compute-hub/services/core/internal/workflows"
)

func TestScreenActions(t *testing.T) {
	ts, client, _, _ := newTestServer(t)
	loginAsOwner(t, ts, client)
	open := enrollAndConnect(t, ts, client, "open", map[string]any{"actions": []string{"ping_agent", "wake_screen", "unlock_screen"}})
	plain := enrollAndConnect(t, ts, client, "plain", map[string]any{"actions": []string{"ping_agent", "wake_screen"}})

	tokResp := postJSON(t, client, ts.URL+"/api/v1/api-tokens", map[string]any{"name": "bot", "scopes": []string{"write:actions"}, "role": "admin", "password": ownerPassword})
	var tok struct {
		Secret string `json:"token"`
	}
	_ = json.NewDecoder(tokResp.Body).Decode(&tok)
	tokResp.Body.Close()
	if tok.Secret == "" {
		t.Fatal("no api token issued")
	}

	tests := []struct {
		name, device, action, password string
		token                          bool
		want                           int
	}{
		{"wake needs no password", plain.deviceID, "wake_screen", "", false, http.StatusAccepted},
		{"token may wake", plain.deviceID, "wake_screen", "", true, http.StatusAccepted},
		{"unlock without opt-in", plain.deviceID, "unlock_screen", ownerPassword, false, http.StatusConflict},
		{"unlock without password", open.deviceID, "unlock_screen", "", false, http.StatusForbidden},
		{"unlock with wrong password", open.deviceID, "unlock_screen", "nope", false, http.StatusForbidden},
		{"token never unlocks", open.deviceID, "unlock_screen", ownerPassword, true, http.StatusForbidden},
		{"unlock", open.deviceID, "unlock_screen", ownerPassword, false, http.StatusAccepted},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			b, _ := json.Marshal(map[string]any{"action_type": tc.action, "password": tc.password})
			req, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/v1/devices/"+tc.device+"/actions", bytes.NewReader(b))
			req.Header.Set("Content-Type", "application/json")
			c := client
			if tc.token {
				c = &http.Client{}
				req.Header.Set("Authorization", "Bearer "+tok.Secret)
			}
			resp, err := c.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			resp.Body.Close()
			if resp.StatusCode != tc.want {
				t.Fatalf("got %d, want %d", resp.StatusCode, tc.want)
			}
		})
	}
}

func TestWorkflowsNeverUnlock(t *testing.T) {
	step := func(action string) []model.WorkflowStep {
		return []model.WorkflowStep{{Type: "device_action", DeviceID: "dev_1", ActionType: action}}
	}
	if err := workflows.ValidateSteps(step("wake_screen")); err != nil {
		t.Fatal(err)
	}
	if workflows.ValidateSteps(step("unlock_screen")) == nil {
		t.Fatal("a workflow may not unlock a screen")
	}
}

func TestScreenLockNeedsAdminSession(t *testing.T) {
	ts, client, _, _ := newTestServer(t)
	loginAsOwner(t, ts, client)
	agent := enrollAndConnect(t, ts, client, "mac", map[string]any{"actions": []string{"ping_agent"}})
	url := ts.URL + "/api/v1/devices/" + agent.deviceID + "/screen-lock"

	resp, err := http.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("without a session: %d", resp.StatusCode)
	}

	go func() {
		for {
			_, data, err := agent.conn.Read(t.Context())
			if err != nil {
				return
			}
			var env struct{ Type, ID string }
			if json.Unmarshal(data, &env) == nil && env.Type == "info_request" {
				b, _ := json.Marshal(map[string]any{"type": "info_response", "id": env.ID, "payload": map[string]any{"locked": true}})
				_ = agent.conn.Write(t.Context(), websocket.MessageText, b)
			}
		}
	}()
	resp, err = client.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out struct{ Locked *bool }
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil || out.Locked == nil || !*out.Locked {
		t.Fatalf("%d %+v %v", resp.StatusCode, out, err)
	}
}

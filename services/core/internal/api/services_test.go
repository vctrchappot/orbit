package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/vctr/compute-hub/services/core/internal/model"
)

type testAgent struct {
	token    string
	deviceID string
	conn     *websocket.Conn
}

func enrollAndConnect(t *testing.T, ts *httptest.Server, client *http.Client, name string, caps map[string]any) testAgent {
	t.Helper()
	tokResp := postJSON(t, client, ts.URL+"/api/v1/enrollment-tokens", map[string]any{"label": name, "expires_in_minutes": 15})
	var tok struct {
		Token string `json:"token"`
	}
	_ = json.NewDecoder(tokResp.Body).Decode(&tok)
	tokResp.Body.Close()
	enrollResp := postJSON(t, &http.Client{}, ts.URL+"/api/v1/agent/enroll", map[string]any{
		"token": tok.Token, "device_name": name, "hostname": name, "os": "linux", "arch": "amd64",
		"agent_version": "0.3.0", "capabilities": caps,
	})
	var enr struct {
		DeviceID   string `json:"device_id"`
		AgentToken string `json:"agent_token"`
	}
	_ = json.NewDecoder(enrollResp.Body).Decode(&enr)
	enrollResp.Body.Close()
	if enrollResp.StatusCode != http.StatusCreated {
		t.Fatalf("enroll %s: %d", name, enrollResp.StatusCode)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(ts.URL, "http")+"/api/v1/agent/ws", &websocket.DialOptions{
		HTTPHeader: http.Header{"Authorization": []string{"Bearer " + enr.AgentToken}},
	})
	if err != nil {
		t.Fatalf("ws dial: %v", err)
	}
	t.Cleanup(func() { conn.Close(websocket.StatusNormalClosure, "done") })
	if _, _, err := conn.Read(ctx); err != nil { // welcome
		t.Fatal(err)
	}
	return testAgent{deviceID: enr.DeviceID, conn: conn, token: enr.AgentToken}
}

func (a testAgent) send(t *testing.T, typ, id string, payload any) {
	t.Helper()
	b, _ := json.Marshal(map[string]any{"type": typ, "id": id, "timestamp": time.Now().UTC(), "payload": payload})
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := a.conn.Write(ctx, websocket.MessageText, b); err != nil {
		t.Fatal(err)
	}
	time.Sleep(60 * time.Millisecond)
}

func getDevice(t *testing.T, client *http.Client, ts *httptest.Server, id string) (model.Device, []model.DeviceAction) {
	t.Helper()
	resp, err := client.Get(ts.URL + "/api/v1/devices/" + id)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var det struct {
		Device  model.Device         `json:"device"`
		Actions []model.DeviceAction `json:"actions"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&det)
	return det.Device, det.Actions
}

func TestServiceActionsAndTelemetry(t *testing.T) {
	ts, client, _, _ := newTestServer(t)
	loginAsOwner(t, ts, client)

	svcCaps := map[string]any{
		"actions":                 []string{"ping_agent", "refresh_metrics", "service_start", "service_stop", "service_restart", "model_unload"},
		"service_control_enabled": true,
		"metrics":                 []string{"cpu", "memory", "gpu", "services"},
	}
	gpuBox := enrollAndConnect(t, ts, client, "GPU box", svcCaps)
	other := enrollAndConnect(t, ts, client, "Other box", map[string]any{"actions": []string{"ping_agent"}})

	containerID := strings.Repeat("ab", 32)
	util, util2 := 40.0, 90.0
	vram := int64(6 << 30)
	gpuBox.send(t, "heartbeat", "", map[string]any{
		"agent_version": "0.3.0", "os": "linux", "arch": "amd64", "capabilities": svcCaps,
		"cpu_usage_percent": 12.5,
		"gpus": []map[string]any{
			{"name": "AMD Radeon RX 9070 XT", "vendor": "amd", "utilization_percent": util, "memory_used_bytes": vram, "source": "sysfs"},
			{"name": "NVIDIA GeForce RTX 5060", "vendor": "nvidia", "utilization_percent": util2, "temperature_c": 71, "source": "nvidia-smi"},
			{"name": "", "vendor": "other"},
		},
		"services": []map[string]any{
			{"id": "ollama", "name": "Ollama", "status": "running", "controls": []string{"start", "stop", "restart", "unload_model", "rm_rf"},
				"models": []map[string]any{{"name": "llama3.2:3b", "vram_bytes": 3 << 30}}},
			{"id": "docker", "name": "Docker Engine", "status": "running", "controls": []string{"start", "stop", "restart"},
				"containers": []map[string]any{{"id": containerID, "name": "open-webui", "image": "open-webui", "state": "running"}, {"id": "zzz", "name": "bad"}}},
			{"id": "sshd", "name": "SSH server", "status": "running"},
			{"id": "evil", "name": "Not a real adapter", "status": "running"},
		},
	})

	dev, _ := getDevice(t, client, ts, gpuBox.deviceID)
	if len(dev.Services) != 3 {
		t.Fatalf("unknown adapters must be dropped, got %+v", dev.Services)
	}
	if got := dev.Services[0].Controls; len(got) != 4 {
		t.Fatalf("unknown controls must be dropped, got %v", got)
	}
	if len(dev.Services[1].Containers) != 1 {
		t.Fatalf("malformed container IDs must be dropped, got %+v", dev.Services[1].Containers)
	}
	if dev.Metrics == nil || len(dev.Metrics.GPUs) != 2 {
		t.Fatalf("expected 2 sanitized GPUs, got %+v", dev.Metrics)
	}

	act := func(body map[string]any) (int, string) {
		resp := postJSON(t, client, ts.URL+"/api/v1/devices/"+gpuBox.deviceID+"/actions", body)
		defer resp.Body.Close()
		var out struct {
			Error struct {
				Code string `json:"code"`
			} `json:"error"`
			Action model.DeviceAction `json:"action"`
		}
		_ = json.NewDecoder(resp.Body).Decode(&out)
		if out.Action.ID != "" {
			return resp.StatusCode, out.Action.ID
		}
		return resp.StatusCode, out.Error.Code
	}

	cases := []struct {
		name string
		body map[string]any
		want int
	}{
		{"missing params", map[string]any{"action_type": "service_start"}, http.StatusBadRequest},
		{"injection target", map[string]any{"action_type": "service_stop", "confirm": true, "params": map[string]any{"service": "docker", "target": "x; reboot"}}, http.StatusBadRequest},
		{"read-only sshd", map[string]any{"action_type": "service_restart", "confirm": true, "params": map[string]any{"service": "sshd"}}, http.StatusBadRequest},
		{"unreported container", map[string]any{"action_type": "service_stop", "confirm": true, "params": map[string]any{"service": "docker", "target": strings.Repeat("cd", 32)}}, http.StatusConflict},
		{"model not loaded", map[string]any{"action_type": "model_unload", "confirm": true, "params": map[string]any{"service": "ollama", "target": "qwen3:8b"}}, http.StatusConflict},
		{"stop needs confirm", map[string]any{"action_type": "service_stop", "params": map[string]any{"service": "ollama"}}, http.StatusBadRequest},
		{"params on non-service action", map[string]any{"action_type": "refresh_metrics", "params": map[string]any{"service": "ollama"}}, http.StatusBadRequest},
	}
	for _, c := range cases {
		if code, detail := act(c.body); code != c.want {
			t.Errorf("%s: got %d (%s), want %d", c.name, code, detail, c.want)
		}
	}

	// Agent without --allow-service-control is refused even for a valid request.
	resp := postJSON(t, client, ts.URL+"/api/v1/devices/"+other.deviceID+"/actions", map[string]any{"action_type": "service_start", "params": map[string]any{"service": "ollama"}})
	resp.Body.Close()
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("non-opted-in agent: want 409, got %d", resp.StatusCode)
	}

	code, actionID := act(map[string]any{"action_type": "service_restart", "confirm": true, "params": map[string]any{"service": "docker", "target": containerID[:12]}})
	if code != http.StatusAccepted {
		t.Fatalf("valid container restart: got %d %s", code, actionID)
	}
	// The agent receives the validated params.
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_, raw, err := gpuBox.conn.Read(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var req struct {
		Type    string `json:"type"`
		Payload struct {
			ActionType string `json:"action_type"`
			Params     struct {
				Service string `json:"service"`
				Target  string `json:"target"`
			} `json:"params"`
		} `json:"payload"`
	}
	_ = json.Unmarshal(raw, &req)
	if req.Type != "action_request" || req.Payload.ActionType != "service_restart" || req.Payload.Params.Service != "docker" || req.Payload.Params.Target != containerID[:12] {
		t.Fatalf("unexpected dispatch: %s", raw)
	}

	// Another device's agent cannot complete this action.
	other.send(t, "action_result", actionID, map[string]any{"action_id": actionID, "action_type": "service_restart", "status": "succeeded", "message": "spoofed"})
	if _, acts := getDevice(t, client, ts, gpuBox.deviceID); acts[0].Status != "dispatched" {
		t.Fatalf("foreign agent completed the action: %+v", acts[0])
	}
	gpuBox.send(t, "action_result", actionID, map[string]any{"action_id": actionID, "action_type": "service_restart", "status": "succeeded", "message": "Restarted container open-webui"})
	if _, acts := getDevice(t, client, ts, gpuBox.deviceID); acts[0].Status != "succeeded" {
		t.Fatalf("owning agent result not recorded: %+v", acts[0])
	}
	// A finished action can't be rewritten.
	gpuBox.send(t, "action_result", actionID, map[string]any{"action_id": actionID, "status": "failed", "message": "rewrite"})
	if _, acts := getDevice(t, client, ts, gpuBox.deviceID); acts[0].Status != "succeeded" {
		t.Fatalf("finished action was rewritten: %+v", acts[0])
	}

	// History: the busiest GPU is recorded.
	hresp, err := client.Get(ts.URL + "/api/v1/devices/" + gpuBox.deviceID + "/metrics?range=1h")
	if err != nil {
		t.Fatal(err)
	}
	var hist struct {
		BucketSeconds int                  `json:"bucket_seconds"`
		Points        []model.MetricBucket `json:"points"`
	}
	_ = json.NewDecoder(hresp.Body).Decode(&hist)
	hresp.Body.Close()
	if hist.BucketSeconds != 30 || len(hist.Points) != 1 {
		t.Fatalf("unexpected history: %+v", hist)
	}
	p := hist.Points[0]
	if p.GPUAvg == nil || *p.GPUAvg != 90 || p.GPUTemperatureMax == nil || *p.GPUTemperatureMax != 71 || p.CPUAvg == nil || *p.CPUAvg != 12.5 {
		t.Fatalf("unexpected history point: %+v", p)
	}
	bad, _ := client.Get(ts.URL + "/api/v1/devices/" + gpuBox.deviceID + "/metrics?range=10y")
	bad.Body.Close()
	if bad.StatusCode != http.StatusBadRequest {
		t.Fatalf("invalid range: want 400, got %d", bad.StatusCode)
	}
}

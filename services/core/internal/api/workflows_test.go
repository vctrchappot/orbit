package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/vctr/compute-hub/services/core/internal/model"
)

func TestWorkflowsAndJobsAPI(t *testing.T) {
	ts, client, _, _ := newTestServer(t)

	// Setup admin
	ok := postJSON(t, client, ts.URL+"/api/v1/auth/setup", map[string]string{
		"setup_token": "setup-token-123",
		"email":       "owner@example.com",
		"name":        "Owner",
		"password":    "a-very-strong-password-123",
	})
	ok.Body.Close()
	if ok.StatusCode != http.StatusCreated {
		t.Fatalf("setup status=%d", ok.StatusCode)
	}

	// Enroll a MacBook agent
	tokResp := postJSON(t, client, ts.URL+"/api/v1/enrollment-tokens", map[string]any{"label": "Mac", "expires_in_minutes": 15})
	var tokData struct {
		Token string `json:"token"`
	}
	_ = json.NewDecoder(tokResp.Body).Decode(&tokData)
	tokResp.Body.Close()

	enrollResp := postJSON(t, &http.Client{}, ts.URL+"/api/v1/agent/enroll", map[string]any{
		"token":         tokData.Token,
		"device_name":   "MacBook Pro M4 Pro",
		"hostname":      "macbook.local",
		"os":            "darwin",
		"arch":          "arm64",
		"agent_version": "0.4.0",
		"capabilities": map[string]any{
			"actions": []string{"ping_agent", "refresh_metrics", "lock_screen", "sleep"},
			"metrics": []string{"cpu", "memory"},
		},
	})
	var enrollData struct {
		DeviceID   string `json:"device_id"`
		AgentToken string `json:"agent_token"`
	}
	_ = json.NewDecoder(enrollResp.Body).Decode(&enrollData)
	enrollResp.Body.Close()

	// Connect mock agent answering ping
	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/api/v1/agent/ws"
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, _, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{
		HTTPHeader: http.Header{"Authorization": []string{"Bearer " + enrollData.AgentToken}},
	})
	if err != nil {
		t.Fatalf("agent dial: %v", err)
	}
	defer conn.Close(websocket.StatusNormalClosure, "done")

	go func() {
		for {
			_, data, err := conn.Read(ctx)
			if err != nil {
				return
			}
			var env model.AgentEnvelope
			if json.Unmarshal(data, &env) != nil {
				continue
			}
			if env.Type == "ping" {
				frame, _ := json.Marshal(map[string]any{"type": "pong", "id": env.ID, "timestamp": time.Now().UTC()})
				_ = conn.Write(ctx, websocket.MessageText, frame)
			}
		}
	}()
	time.Sleep(50 * time.Millisecond)

	// 1. Destructive scheduled workflow must be rejected
	badSched := postJSON(t, client, ts.URL+"/api/v1/workflows", map[string]any{
		"name":                      "Bad Scheduled Sleep",
		"schedule_kind":             "interval",
		"schedule_interval_minutes": 15,
		"steps": []map[string]any{
			{"type": "device_action", "device_id": enrollData.DeviceID, "action_type": "sleep"},
		},
	})
	badSched.Body.Close()
	if badSched.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for destructive schedule, got %d", badSched.StatusCode)
	}

	// 2. Manual destructive workflow succeeds creation, requires confirm=true on run
	destResp := postJSON(t, client, ts.URL+"/api/v1/workflows", map[string]any{
		"name": "Sleep Mac",
		"steps": []map[string]any{
			{"type": "device_action", "device_id": enrollData.DeviceID, "action_type": "sleep"},
		},
	})
	var destData struct {
		Workflow model.Workflow `json:"workflow"`
	}
	_ = json.NewDecoder(destResp.Body).Decode(&destData)
	destResp.Body.Close()
	if destResp.StatusCode != http.StatusCreated || !destData.Workflow.RequiresConfirm {
		t.Fatalf("expected created destructive workflow, status=%d wf=%+v", destResp.StatusCode, destData.Workflow)
	}
	noConfirmRun := postJSON(t, client, ts.URL+"/api/v1/workflows/"+destData.Workflow.ID+"/run", map[string]any{"confirm": false})
	noConfirmRun.Body.Close()
	if noConfirmRun.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 without confirm, got %d", noConfirmRun.StatusCode)
	}

	// 3. Create safe MacBook health workflow (wait_for_online + ping_agent + notify) and run it
	safeResp := postJSON(t, client, ts.URL+"/api/v1/workflows", map[string]any{
		"name":                      "MacBook Health Check",
		"schedule_kind":             "interval",
		"schedule_interval_minutes": 30,
		"steps": []map[string]any{
			{"type": "wait_for_online", "device_id": enrollData.DeviceID, "timeout_seconds": 15},
			{"type": "device_action", "device_id": enrollData.DeviceID, "action_type": "ping_agent"},
			{"type": "notify", "message": "MacBook is healthy"},
		},
	})
	var safeData struct {
		Workflow model.Workflow `json:"workflow"`
	}
	_ = json.NewDecoder(safeResp.Body).Decode(&safeData)
	safeResp.Body.Close()
	if safeResp.StatusCode != http.StatusCreated {
		t.Fatalf("expected 201 creating safe workflow, got %d", safeResp.StatusCode)
	}

	runResp := postJSON(t, client, ts.URL+"/api/v1/workflows/"+safeData.Workflow.ID+"/run", map[string]any{})
	var runData struct {
		Job model.Job `json:"job"`
	}
	_ = json.NewDecoder(runResp.Body).Decode(&runData)
	runResp.Body.Close()
	if runResp.StatusCode != http.StatusAccepted {
		t.Fatalf("expected 202 running workflow, got %d", runResp.StatusCode)
	}

	// Poll job detail until succeeded
	deadline := time.Now().Add(4 * time.Second)
	var detail struct {
		Job  model.Job      `json:"job"`
		Logs []model.JobLog `json:"logs"`
	}
	for time.Now().Before(deadline) {
		resp, err := client.Get(ts.URL + "/api/v1/jobs/" + runData.Job.ID)
		if err != nil {
			t.Fatal(err)
		}
		_ = json.NewDecoder(resp.Body).Decode(&detail)
		resp.Body.Close()
		if detail.Job.Status == "succeeded" || detail.Job.Status == "failed" {
			break
		}
		time.Sleep(40 * time.Millisecond)
	}
	if detail.Job.Status != "succeeded" {
		t.Fatalf("expected job succeeded, got status=%s err=%s", detail.Job.Status, detail.Job.ErrorMessage)
	}
	if len(detail.Logs) < 4 {
		t.Fatalf("expected streamed job logs, got %d", len(detail.Logs))
	}

	// 4. List workflows includes Mac-first templates
	listResp, err := client.Get(ts.URL + "/api/v1/workflows")
	if err != nil {
		t.Fatal(err)
	}
	var listData struct {
		Workflows []model.Workflow `json:"workflows"`
		Templates []any            `json:"templates"`
	}
	_ = json.NewDecoder(listResp.Body).Decode(&listData)
	listResp.Body.Close()
	if len(listData.Workflows) != 2 || len(listData.Templates) < 3 {
		t.Fatalf("expected 2 workflows & >=3 templates, got %d / %d", len(listData.Workflows), len(listData.Templates))
	}
}

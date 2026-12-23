package api

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/vctr/compute-hub/services/core/internal/model"
)

func decodeBody(t *testing.T, resp *http.Response, want int, out any) {
	t.Helper()
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != want {
		t.Fatalf("status %d, want %d: %s", resp.StatusCode, want, b)
	}
	if out != nil {
		if err := json.Unmarshal(b, out); err != nil {
			t.Fatal(err)
		}
	}
}

// answerActions plays the agent: it confirms every action and reports its type.
func answerActions(t *testing.T, a testAgent) <-chan string {
	got := make(chan string, 16)
	go func() {
		for {
			_, data, err := a.conn.Read(context.Background())
			if err != nil {
				return
			}
			var env struct {
				Type    string `json:"type"`
				Payload struct {
					ActionID   string `json:"action_id"`
					ActionType string `json:"action_type"`
				} `json:"payload"`
			}
			if json.Unmarshal(data, &env) != nil || env.Type != "action_request" {
				continue
			}
			b, _ := json.Marshal(map[string]any{"type": "action_result", "payload": map[string]any{
				"action_id": env.Payload.ActionID, "status": "succeeded", "message": "done",
			}})
			_ = a.conn.Write(context.Background(), 1, b)
			got <- env.Payload.ActionType
		}
	}()
	return got
}

func waitJob(t *testing.T, client *http.Client, ts *httptest.Server, id string) model.Job {
	t.Helper()
	for range 200 {
		resp, err := client.Get(ts.URL + "/api/v1/jobs/" + id)
		if err != nil {
			t.Fatal(err)
		}
		var out struct {
			Job model.Job `json:"job"`
		}
		decodeBody(t, resp, http.StatusOK, &out)
		if out.Job.Status != "queued" && out.Job.Status != "running" {
			return out.Job
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("job did not finish")
	return model.Job{}
}

func TestSessionSleepsOnlyWhenIdle(t *testing.T) {
	ts, client, _, _ := newTestServer(t)
	loginAsOwner(t, ts, client)
	// One "minute" is 100ms, sampled every 20ms.
	testServer.workflows.IdleUnit, testServer.workflows.SampleEvery = 100*time.Millisecond, 20*time.Millisecond

	caps := map[string]any{"actions": []string{"ping_agent", "sleep"}, "power_actions_enabled": true}
	box := enrollAndConnect(t, ts, client, "Box", caps)
	beat := func(cpu float64) {
		box.send(t, "heartbeat", "", map[string]any{
			"agent_version": "0.3.0", "os": "linux", "arch": "amd64", "capabilities": caps, "cpu_usage_percent": cpu,
		})
	}
	beat(80)

	var created struct {
		Workflow model.Workflow `json:"workflow"`
	}
	step := map[string]any{"type": "sleep_when_idle", "device_id": box.deviceID, "idle_minutes": 3}
	decodeBody(t, postJSON(t, client, ts.URL+"/api/v1/workflows", map[string]any{"name": "Session", "steps": []any{step}}),
		http.StatusCreated, &created)
	if !created.Workflow.RequiresConfirm {
		t.Fatal("a session that sleeps must ask for confirmation")
	}
	var run struct {
		Job model.Job `json:"job"`
	}
	decodeBody(t, postJSON(t, client, ts.URL+"/api/v1/workflows/"+created.Workflow.ID+"/run", map[string]any{"confirm": true}),
		http.StatusAccepted, &run)

	actions := answerActions(t, box)
	select {
	case a := <-actions:
		t.Fatalf("sent %q to a busy device", a)
	case <-time.After(600 * time.Millisecond):
	}
	idleFrom := time.Now()
	beat(2)
	select {
	case a := <-actions:
		if a != "sleep" || time.Since(idleFrom) < 250*time.Millisecond {
			t.Fatalf("got %q after %s", a, time.Since(idleFrom))
		}
	case <-time.After(3 * time.Second):
		t.Fatal("idle device was not put to sleep")
	}
	if job := waitJob(t, client, ts, run.Job.ID); job.Status != "succeeded" {
		t.Fatalf("job %s: %s", job.Status, job.ErrorMessage)
	}
}

// eventually gives an asynchronous effect up to five seconds to show.
func eventually(ok func() bool) {
	for i := 0; i < 250 && !ok(); i++ {
		time.Sleep(20 * time.Millisecond)
	}
}

func TestEventAutomations(t *testing.T) {
	ts, client, _, _ := newTestServer(t)
	loginAsOwner(t, ts, client)
	testServer.workflows.Settle, testServer.workflows.OfflineAfter = 0, 50*time.Millisecond

	caps := map[string]any{"actions": []string{"ping_agent", "sleep", "service_start"}, "service_control_enabled": true}
	box := enrollAndConnect(t, ts, client, "Box", caps)
	other := enrollAndConnect(t, ts, client, "Other", caps)
	ollama := func(status string) {
		box.send(t, "heartbeat", "", map[string]any{
			"agent_version": "0.3.0", "os": "linux", "arch": "amd64", "capabilities": caps,
			"services": []map[string]any{{"id": "ollama", "name": "Ollama", "status": status, "controls": []string{"start"}}},
		})
	}
	notify := []any{map[string]any{"type": "notify", "message": "hello"}}
	url := ts.URL + "/api/v1/workflows"

	// Arming an automation that sleeps a device needs confirmation; one that
	// shuts it down is never allowed.
	sleepy := map[string]any{"name": "Night", "trigger": map[string]any{"type": "daily", "time": "23:00"},
		"steps": []any{map[string]any{"type": "sleep_when_idle", "device_id": box.deviceID, "idle_minutes": 5}}}
	decodeBody(t, postJSON(t, client, url, sleepy), http.StatusBadRequest, nil)
	sleepy["confirm"] = true
	decodeBody(t, postJSON(t, client, url, sleepy), http.StatusCreated, nil)
	decodeBody(t, postJSON(t, client, url, map[string]any{"name": "Off", "confirm": true,
		"trigger": map[string]any{"type": "device_offline", "device_id": box.deviceID},
		"steps":   []any{map[string]any{"type": "device_action", "device_id": other.deviceID, "action_type": "shutdown"}}}),
		http.StatusBadRequest, nil)
	for _, bad := range []map[string]any{
		{"type": "daily", "time": "25:00"}, {"type": "device_online"}, {"type": "cron"},
		{"type": "device_online", "device_id": "dev_missing"},
	} {
		decodeBody(t, postJSON(t, client, url, map[string]any{"name": "Bad", "trigger": bad, "steps": notify}), http.StatusBadRequest, nil)
	}

	for _, tr := range []map[string]any{
		{"type": "service_stopped", "device_id": box.deviceID, "service": "ollama"},
		{"type": "device_offline", "device_id": box.deviceID},
	} {
		decodeBody(t, postJSON(t, client, url, map[string]any{"name": tr["type"], "trigger": tr, "steps": notify}), http.StatusCreated, nil)
	}
	// A condition that is not met keeps the automation quiet.
	today := int(time.Now().Weekday())
	decodeBody(t, postJSON(t, client, url, map[string]any{"name": "never today", "steps": notify,
		"trigger":    map[string]any{"type": "device_offline", "device_id": box.deviceID},
		"conditions": map[string]any{"days": []int{(today + 1) % 7}}}), http.StatusCreated, nil)

	runs := func() map[string]int {
		resp, err := client.Get(ts.URL + "/api/v1/jobs")
		if err != nil {
			t.Fatal(err)
		}
		var out struct {
			Jobs []model.Job `json:"jobs"`
		}
		decodeBody(t, resp, http.StatusOK, &out)
		m := map[string]int{}
		for _, j := range out.Jobs {
			m[j.WorkflowName]++
		}
		return m
	}

	ollama("stopped") // never seen running: not a change
	ollama("running")
	if n := runs()["service_stopped"]; n != 0 {
		t.Fatalf("fired %d times before anything stopped", n)
	}
	ollama("stopped")
	ollama("running")
	ollama("stopped") // within the cooldown
	// The last heartbeat may still be on its way on a slow machine.
	eventually(func() bool { return runs()["service_stopped"] == 1 })
	if n := runs()["service_stopped"]; n != 1 {
		t.Fatalf("service_stopped runs = %d, want 1", n)
	}

	_ = box.conn.Close(1000, "bye")
	eventually(func() bool { return runs()["device_offline"] == 1 })
	time.Sleep(300 * time.Millisecond) // nothing else may follow
	got := runs()
	if got["device_offline"] != 1 || got["never today"] != 0 {
		t.Fatalf("runs after disconnect: %v", got)
	}
}

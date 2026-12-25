package api

import (
	"net/http"
	"testing"
	"time"

	"github.com/vctr/compute-hub/services/core/internal/store"
)

func TestTimeline(t *testing.T) {
	ts, client, _, _ := newTestServer(t)
	resp, err := client.Get(ts.URL + "/api/v1/timeline")
	if err != nil {
		t.Fatal(err)
	}
	decodeBody(t, resp, http.StatusUnauthorized, nil)

	loginAsOwner(t, ts, client)
	busy := enrollAndConnect(t, ts, client, "Busy", map[string]any{"actions": []string{"ping_agent"}})
	quiet := enrollAndConnect(t, ts, client, "Quiet", map[string]any{"actions": []string{"ping_agent"}})
	busy.send(t, "heartbeat", "", map[string]any{"agent_version": "0.3.0", "os": "linux", "arch": "amd64", "cpu_usage_percent": 5})

	resp, err = client.Get(ts.URL + "/api/v1/timeline")
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		From, To time.Time
		Online   map[string][]struct{ From, To time.Time }
		Uptime   map[string]struct {
			OnlineSeconds int64 `json:"online_seconds"`
			TotalSeconds  int64 `json:"total_seconds"`
		}
		Gaps    map[string][]any
		Planned []any
	}
	decodeBody(t, resp, http.StatusOK, &got)
	if len(got.Online[busy.deviceID]) != 1 {
		t.Errorf("a reporting device needs a span: %+v", got.Online)
	}
	if s, ok := got.Online[quiet.deviceID]; !ok || s == nil || len(s) != 0 {
		t.Errorf("a silent device needs an empty list: %+v", got.Online)
	}
	if up, ok := got.Uptime[quiet.deviceID]; ok && up.OnlineSeconds != 0 {
		t.Errorf("a silent device was never online: %+v", up)
	}
	for id, gaps := range got.Gaps {
		if gaps == nil {
			t.Errorf("%s needs a list of gaps, even an empty one", id)
		}
	}
	if _, ok := got.Gaps[busy.deviceID]; !ok {
		t.Errorf("no gaps for a device with uptime: %+v", got.Gaps)
	}
	resp, err = client.Get(ts.URL + "/api/v1/devices/" + busy.deviceID + "/metrics?range=7d")
	if err != nil {
		t.Fatal(err)
	}
	var history struct {
		Online []struct{ From, To time.Time }
		Uptime *struct {
			TotalSeconds int64 `json:"total_seconds"`
		}
	}
	decodeBody(t, resp, http.StatusOK, &history)
	// The device was added a moment ago, so its uptime must not cover seven days.
	if len(history.Online) != 1 || (history.Uptime != nil && history.Uptime.TotalSeconds > 60) {
		t.Errorf("unexpected uptime: %+v", history)
	}
	if got.Planned == nil || got.To.Sub(got.From) != timelinePast {
		t.Errorf("unexpected frame: %+v", got)
	}
}

func TestAgentReportsPauses(t *testing.T) {
	ts, client, _, st := newTestServer(t)
	loginAsOwner(t, ts, client)
	pc := enrollAndConnect(t, ts, client, "PC", map[string]any{"actions": []string{"ping_agent"}})
	since := time.Now().Add(-time.Hour).UTC()
	from, to := since.Add(10*time.Minute), since.Add(20*time.Minute)
	pause := func(kind, by string) map[string]any {
		return map[string]any{"pauses": []any{map[string]any{"from": from, "to": to, "kind": kind, "by": by}}}
	}
	pc.send(t, "pauses", "", pause("<b>", ""))
	pc.send(t, "pauses", "", pause("restart", "<script>"))
	pc.send(t, "pauses", "", pause("crash", ""))
	pc.send(t, "pauses", "", pause("crash", "")) // every connection sends them again
	spans := []store.Span{{From: since, To: from}, {From: to, To: time.Now()}}
	var gaps []store.Pause
	for range 100 {
		rec, err := st.PauseRecords(t.Context(), since)
		if err != nil {
			t.Fatal(err)
		}
		if gaps = rec.Gaps(pc.deviceID, spans, since, time.Now(), nil, true, 45*time.Second); gaps[0].Kind != "" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if len(gaps) != 1 || gaps[0].Kind != "crash" || gaps[0].By != "" {
		t.Fatalf("%+v", gaps)
	}
}

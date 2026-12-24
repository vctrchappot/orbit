package api

import (
	"net/http"
	"testing"
	"time"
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
		Planned  []any
	}
	decodeBody(t, resp, http.StatusOK, &got)
	if len(got.Online[busy.deviceID]) != 1 {
		t.Errorf("a reporting device needs a span: %+v", got.Online)
	}
	if s, ok := got.Online[quiet.deviceID]; !ok || s == nil || len(s) != 0 {
		t.Errorf("a silent device needs an empty list: %+v", got.Online)
	}
	if got.Planned == nil || got.To.Sub(got.From) != timelinePast {
		t.Errorf("unexpected frame: %+v", got)
	}
}

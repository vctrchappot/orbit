package api

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/vctr/compute-hub/services/core/internal/model"
	"github.com/vctr/compute-hub/services/core/internal/probe"
)

func TestNetworkReachabilityProbeAPI(t *testing.T) {
	ts, client, _, _ := newTestServer(t)

	ok := postJSON(t, client, ts.URL+"/api/v1/auth/setup", map[string]string{
		"setup_token": "setup-token-123",
		"email":       "owner@example.com",
		"name":        "Owner",
		"password":    "a-very-strong-password-123",
	})
	ok.Body.Close()

	// Create a real device pointing to loopback (guaranteed reachable via ping or local listener)
	devResp := postJSON(t, client, ts.URL+"/api/v1/devices", map[string]any{
		"name":   "MacBook Pro M4 Pro",
		"os":     "darwin",
		"lan_ip": "127.0.0.1",
	})
	var devData struct {
		Device model.Device `json:"device"`
	}
	_ = json.NewDecoder(devResp.Body).Decode(&devData)
	devResp.Body.Close()

	// Probe single device
	pResp := postJSON(t, client, ts.URL+"/api/v1/devices/"+devData.Device.ID+"/probe", map[string]any{})
	var pData struct {
		Probe probe.DeviceProbe `json:"probe"`
	}
	_ = json.NewDecoder(pResp.Body).Decode(&pData)
	pResp.Body.Close()
	if pResp.StatusCode != http.StatusOK || pData.Probe.DeviceID != devData.Device.ID || len(pData.Probe.Targets) != 1 {
		t.Fatalf("unexpected probe response: status=%d data=%+v", pResp.StatusCode, pData)
	}

	// Probe all network devices
	allResp := postJSON(t, client, ts.URL+"/api/v1/network/probe-all", map[string]any{})
	var allData struct {
		Probes []probe.DeviceProbe `json:"probes"`
	}
	_ = json.NewDecoder(allResp.Body).Decode(&allData)
	allResp.Body.Close()
	if allResp.StatusCode != http.StatusOK || len(allData.Probes) != 1 {
		t.Fatalf("unexpected probe-all response: status=%d data=%+v", allResp.StatusCode, allData)
	}
}

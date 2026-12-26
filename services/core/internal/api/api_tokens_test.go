package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/vctr/compute-hub/services/core/internal/model"
)

func TestScopedAPITokensAndAuditTrail(t *testing.T) {
	ts, client, wolFake, _ := newTestServer(t)

	// Setup admin
	ok := postJSON(t, client, ts.URL+"/api/v1/auth/setup", map[string]string{
		"setup_token": "setup-token-123",
		"email":       "owner@example.com",
		"name":        "Owner",
		"password":    "a-very-strong-password-123",
	})
	ok.Body.Close()

	// Create a real device with MAC address
	devResp := postJSON(t, client, ts.URL+"/api/v1/devices", map[string]any{
		"name":        "MacBook Pro M4 Pro",
		"os":          "darwin",
		"mac_address": "AA:BB:CC:DD:EE:22",
	})
	var devData struct {
		Device model.Device `json:"device"`
	}
	_ = json.NewDecoder(devResp.Body).Decode(&devData)
	devResp.Body.Close()

	// 1. Mint a read-only MCP token
	roResp := postJSON(t, client, ts.URL+"/api/v1/api-tokens", map[string]any{
		"name":     "MCP Read Only",
		"password": "a-very-strong-password-123",
		"scopes":   []string{"read:devices", "read:audit"},
	})
	var roData struct {
		APIToken model.APIToken `json:"api_token"`
		Token    string         `json:"token"`
	}
	_ = json.NewDecoder(roResp.Body).Decode(&roData)
	roResp.Body.Close()
	if roResp.StatusCode != http.StatusCreated || !strings.HasPrefix(roData.Token, "chm_") {
		t.Fatalf("expected 201 with chm_ token, got %d %q", roResp.StatusCode, roData.Token)
	}

	// Read-only token can list devices
	req, _ := http.NewRequest(http.MethodGet, ts.URL+"/api/v1/devices", nil)
	req.Header.Set("Authorization", "Bearer "+roData.Token)
	r1, err := (&http.Client{}).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	r1.Body.Close()
	if r1.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 listing devices with read:devices token, got %d", r1.StatusCode)
	}

	// Read-only token CANNOT wake device or mint new API tokens
	wakeReq, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/v1/devices/"+devData.Device.ID+"/wake", strings.NewReader("{}"))
	wakeReq.Header.Set("Authorization", "Bearer "+roData.Token)
	r2, _ := (&http.Client{}).Do(wakeReq)
	r2.Body.Close()
	if r2.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 waking with read-only token, got %d", r2.StatusCode)
	}

	mintReq, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/v1/api-tokens", strings.NewReader(`{"name":"escalation","scopes":["read:devices"]}`))
	mintReq.Header.Set("Authorization", "Bearer "+roData.Token)
	r3, _ := (&http.Client{}).Do(mintReq)
	r3.Body.Close()
	if r3.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 minting token via API token, got %d", r3.StatusCode)
	}

	// 2. Mint a token with write:wake scope and verify wake succeeds + logs actor_type="mcp"
	rwResp := postJSON(t, client, ts.URL+"/api/v1/api-tokens", map[string]any{
		"name":     "MCP Wake",
		"password": "a-very-strong-password-123",
		"scopes":   []string{"read:devices", "write:wake"},
	})
	var rwData struct {
		APIToken model.APIToken `json:"api_token"`
		Token    string         `json:"token"`
	}
	_ = json.NewDecoder(rwResp.Body).Decode(&rwData)
	rwResp.Body.Close()

	wakeReq2, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/v1/devices/"+devData.Device.ID+"/wake", strings.NewReader("{}"))
	wakeReq2.Header.Set("Authorization", "Bearer "+rwData.Token)
	r4, _ := (&http.Client{}).Do(wakeReq2)
	r4.Body.Close()
	if r4.StatusCode != http.StatusAccepted || wolFake.calls != 1 {
		t.Fatalf("expected 202 and 1 wol call, got %d calls=%d", r4.StatusCode, wolFake.calls)
	}

	// Check audit log recorded actor_type="mcp"
	audResp, _ := client.Get(ts.URL + "/api/v1/audit-logs?action=device.wake")
	var audData struct {
		AuditLogs []model.AuditLog `json:"audit_logs"`
	}
	_ = json.NewDecoder(audResp.Body).Decode(&audData)
	audResp.Body.Close()
	if len(audData.AuditLogs) == 0 || audData.AuditLogs[0].ActorType != "mcp" {
		t.Fatalf("expected actor_type=mcp in audit log, got %+v", audData.AuditLogs)
	}

	// 3. Revoke token and verify immediate 401
	delReq, _ := http.NewRequest(http.MethodDelete, ts.URL+"/api/v1/api-tokens/"+rwData.APIToken.ID, nil)
	delResp, _ := client.Do(delReq)
	delResp.Body.Close()
	if delResp.StatusCode != http.StatusNoContent {
		t.Fatalf("expected 204 revoking token, got %d", delResp.StatusCode)
	}

	reqAfter, _ := http.NewRequest(http.MethodGet, ts.URL+"/api/v1/devices", nil)
	reqAfter.Header.Set("Authorization", "Bearer "+rwData.Token)
	r5, _ := (&http.Client{}).Do(reqAfter)
	r5.Body.Close()
	if r5.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 after revocation, got %d", r5.StatusCode)
	}
}

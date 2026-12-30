package api

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/vctr/compute-hub/services/core/internal/audit"
	"github.com/vctr/compute-hub/services/core/internal/auth"
	"github.com/vctr/compute-hub/services/core/internal/config"
	"github.com/vctr/compute-hub/services/core/internal/db"
	"github.com/vctr/compute-hub/services/core/internal/hub"
	"github.com/vctr/compute-hub/services/core/internal/model"
	"github.com/vctr/compute-hub/services/core/internal/store"
)

type fakeWolSender struct {
	sentMAC string
	calls   int
}

func (f *fakeWolSender) Send(mac, _ string, _ int) (string, error) {
	f.calls++
	f.sentMAC = strings.ToUpper(mac)
	return f.sentMAC, nil
}

// testReleaseDir is the release directory of the most recent test server.
var testReleaseDir string

// testServer is the most recent test server, for shortening its timings.
var testServer *Server

// testDB is its database.
var testDB *sql.DB

func newTestServer(t *testing.T) (*httptest.Server, *http.Client, *fakeWolSender, *store.Store) {
	t.Helper()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	sqlDB, err := db.Open(context.Background(), ":memory:", logger)
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })

	testDB = sqlDB
	st := store.New(sqlDB)
	h := hub.New(logger)
	aud := audit.NewRecorder(st, logger, nil)
	wolFake := &fakeWolSender{}
	cfg := config.Config{
		Env:               "test",
		ListenAddr:        "127.0.0.1:0",
		DBPath:            ":memory:",
		AllowedOrigins:    []string{"http://127.0.0.1:3000"},
		CookieSecure:      false,
		SessionTTL:        24 * time.Hour,
		HeartbeatInterval: 15 * time.Second,
		HeartbeatTimeout:  45 * time.Second,
		WolBroadcast:      "255.255.255.255",
		WolPort:           9,
		Version:           "0.1.0-test",
		ReleaseDir:        t.TempDir(),
		CIDir:             t.TempDir(),
		EnergyDir:         t.TempDir(),
		PushKeyPath:       filepath.Join(t.TempDir(), "push.key"),
		HelperKeyPath:     filepath.Join(t.TempDir(), "helper.key"),
	}
	testReleaseDir = cfg.ReleaseDir
	srv := NewServer(cfg, st, h, aud, wolFake, auth.NewSetupTokenGate("setup-token-123"), logger)
	testServer = srv
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)

	jar, _ := cookiejar.New(nil)
	client := &http.Client{Jar: jar, Timeout: 5 * time.Second}
	return ts, client, wolFake, st
}

func postJSON(t *testing.T, client *http.Client, url string, body any) *http.Response {
	t.Helper()
	b, _ := json.Marshal(body)
	resp, err := client.Post(url, "application/json", bytes.NewReader(b))
	if err != nil {
		t.Fatalf("POST %s failed: %v", url, err)
	}
	return resp
}

func TestEndToEndVerticalSlice(t *testing.T) {
	ts, client, wolFake, _ := newTestServer(t)

	// 1. Unauthenticated request blocked.
	resp, err := client.Get(ts.URL + "/api/v1/devices")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 before login, got %d", resp.StatusCode)
	}

	// 2. Setup rejects wrong token, accepts valid token once.
	bad := postJSON(t, client, ts.URL+"/api/v1/auth/setup", map[string]string{
		"setup_token": "wrong",
		"email":       "owner@example.com",
		"name":        "Owner",
		"password":    "a-very-strong-password-123",
	})
	bad.Body.Close()
	if bad.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for bad setup token, got %d", bad.StatusCode)
	}

	ok := postJSON(t, client, ts.URL+"/api/v1/auth/setup", map[string]string{
		"setup_token": "setup-token-123",
		"email":       "owner@example.com",
		"name":        "Owner",
		"password":    "a-very-strong-password-123",
	})
	ok.Body.Close()
	if ok.StatusCode != http.StatusCreated {
		t.Fatalf("expected 201 for setup, got %d", ok.StatusCode)
	}

	// Second setup attempt must fail.
	second := postJSON(t, client, ts.URL+"/api/v1/auth/setup", map[string]string{
		"setup_token": "setup-token-123",
		"email":       "attacker@example.com",
		"name":        "Attacker",
		"password":    "another-strong-password",
	})
	second.Body.Close()
	if second.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for repeat setup, got %d", second.StatusCode)
	}

	// 3. Create enrollment token and enroll a MacBook agent.
	tokResp := postJSON(t, client, ts.URL+"/api/v1/enrollment-tokens", map[string]any{
		"label":              "MacBook Pro",
		"expires_in_minutes": 15,
	})
	defer tokResp.Body.Close()
	if tokResp.StatusCode != http.StatusCreated {
		t.Fatalf("expected 201 creating enrollment token, got %d", tokResp.StatusCode)
	}
	var tokData struct {
		Token string `json:"token"`
	}
	if err := json.NewDecoder(tokResp.Body).Decode(&tokData); err != nil {
		t.Fatal(err)
	}

	enrollResp := postJSON(t, &http.Client{}, ts.URL+"/api/v1/agent/enroll", map[string]any{
		"token":         tokData.Token,
		"device_name":   "MacBook Pro M4 Pro",
		"hostname":      "macbook.local",
		"os":            "darwin",
		"os_version":    "macOS 27.2.1",
		"arch":          "arm64",
		"cpu_model":     "Apple M4 Pro",
		"mac_address":   "aa:bb:cc:dd:ee:11",
		"agent_version": "0.1.0",
		"capabilities": map[string]any{
			"actions":               []string{"ping_agent", "refresh_metrics", "lock_screen"},
			"power_actions_enabled": false,
			"metrics":               []string{"cpu", "memory", "disk"},
		},
	})
	defer enrollResp.Body.Close()
	if enrollResp.StatusCode != http.StatusCreated {
		t.Fatalf("expected 201 enrolling agent, got %d", enrollResp.StatusCode)
	}
	var enrollData struct {
		DeviceID   string `json:"device_id"`
		AgentToken string `json:"agent_token"`
	}
	if err := json.NewDecoder(enrollResp.Body).Decode(&enrollData); err != nil {
		t.Fatal(err)
	}

	// Reusing single-use enrollment token must fail.
	reuse := postJSON(t, &http.Client{}, ts.URL+"/api/v1/agent/enroll", map[string]any{
		"token":       tokData.Token,
		"device_name": "Rogue",
	})
	reuse.Body.Close()
	if reuse.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 reusing enrollment token, got %d", reuse.StatusCode)
	}

	// 4. Send Wake-on-LAN request while offline -> status=sent, device=waking.
	wakeResp := postJSON(t, client, ts.URL+"/api/v1/devices/"+enrollData.DeviceID+"/wake", map[string]any{})
	wakeResp.Body.Close()
	if wakeResp.StatusCode != http.StatusAccepted {
		t.Fatalf("expected 202 for wake request, got %d", wakeResp.StatusCode)
	}
	if wolFake.calls != 1 || wolFake.sentMAC != "AA:BB:CC:DD:EE:11" {
		t.Fatalf("expected fake WoL call, got calls=%d mac=%s", wolFake.calls, wolFake.sentMAC)
	}

	// 5. Connect agent WS, send heartbeat, verify device is online & wake request resolved to reconnected.
	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/api/v1/agent/ws"
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, _, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{
		HTTPHeader: http.Header{"Authorization": []string{"Bearer " + enrollData.AgentToken}},
	})
	if err != nil {
		t.Fatalf("agent ws dial failed: %v", err)
	}
	defer conn.Close(websocket.StatusNormalClosure, "test done")

	// Read welcome frame
	_, welcomeBytes, err := conn.Read(ctx)
	if err != nil {
		t.Fatalf("read welcome: %v", err)
	}
	if !strings.Contains(string(welcomeBytes), `"welcome"`) {
		t.Fatalf("expected welcome frame, got %s", string(welcomeBytes))
	}

	cpuPct := 14.5
	memTotal := int64(25769803776)
	memUsed := int64(12000000000)
	hbPayload, _ := json.Marshal(model.HeartbeatPayload{
		AgentVersion:     "0.1.0",
		Hostname:         "macbook.local",
		OS:               "darwin",
		OSVersion:        "macOS 27.2.1",
		Arch:             "arm64",
		CPUUsagePercent:  &cpuPct,
		MemoryTotalBytes: &memTotal,
		MemoryUsedBytes:  &memUsed,
		Capabilities: model.DeviceCapabilities{
			Actions: []string{"ping_agent", "refresh_metrics", "lock_screen"},
			Metrics: []string{"cpu", "memory"},
		},
	})
	hbFrame, _ := json.Marshal(map[string]any{
		"type":      "heartbeat",
		"timestamp": time.Now().UTC(),
		"payload":   json.RawMessage(hbPayload),
	})
	if err := conn.Write(ctx, websocket.MessageText, hbFrame); err != nil {
		t.Fatalf("write heartbeat: %v", err)
	}
	time.Sleep(50 * time.Millisecond)

	// Verify device detail shows online, metrics, and reconnected wake request.
	detResp, err := client.Get(ts.URL + "/api/v1/devices/" + enrollData.DeviceID)
	if err != nil {
		t.Fatal(err)
	}
	defer detResp.Body.Close()
	var det struct {
		Device       model.Device        `json:"device"`
		WakeRequests []model.WakeRequest `json:"wake_requests"`
		AuditLogs    []model.AuditLog    `json:"audit_logs"`
	}
	if err := json.NewDecoder(detResp.Body).Decode(&det); err != nil {
		t.Fatal(err)
	}
	if det.Device.Status != model.StatusOnline {
		t.Fatalf("expected device online, got %s", det.Device.Status)
	}
	if det.Device.Metrics == nil || det.Device.Metrics.CPUUsagePercent == nil || *det.Device.Metrics.CPUUsagePercent != 14.5 {
		t.Fatalf("expected real heartbeat CPU metric 14.5, got %+v", det.Device.Metrics)
	}
	if len(det.WakeRequests) != 1 || det.WakeRequests[0].Status != "reconnected" {
		t.Fatalf("expected wake request resolved to reconnected, got %+v", det.WakeRequests)
	}
	if len(det.AuditLogs) == 0 {
		t.Fatal("expected audit log entries recorded")
	}

	// 6. Reject unknown / shell action and require confirm for destructive actions.
	badAct := postJSON(t, client, ts.URL+"/api/v1/devices/"+enrollData.DeviceID+"/actions", map[string]any{
		"action_type": "exec_shell",
	})
	badAct.Body.Close()
	if badAct.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for disallowed action, got %d", badAct.StatusCode)
	}

	noConfirm := postJSON(t, client, ts.URL+"/api/v1/devices/"+enrollData.DeviceID+"/actions", map[string]any{
		"action_type": "restart",
		"confirm":     false,
	})
	noConfirm.Body.Close()
	if noConfirm.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for missing confirmation, got %d", noConfirm.StatusCode)
	}

	// 7. Revoke agent credentials without confirm fails, with confirm succeeds.
	revNo := postJSON(t, client, ts.URL+"/api/v1/devices/"+enrollData.DeviceID+"/revoke-agent", map[string]any{"confirm": false})
	revNo.Body.Close()
	if revNo.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 revoking without confirm, got %d", revNo.StatusCode)
	}
	revYes := postJSON(t, client, ts.URL+"/api/v1/devices/"+enrollData.DeviceID+"/revoke-agent", map[string]any{"confirm": true})
	revYes.Body.Close()
	if revYes.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 revoking with confirm, got %d", revYes.StatusCode)
	}

	// Reconnecting with revoked token must fail.
	_, revResp, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{
		HTTPHeader: http.Header{"Authorization": []string{"Bearer " + enrollData.AgentToken}},
	})
	if err == nil {
		t.Fatal("expected revoked agent ws dial to fail")
	}
	if revResp != nil && revResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 after revocation, got %d", revResp.StatusCode)
	}
}

// loginAsOwner completes first-run setup and returns an authenticated client.
func loginAsOwner(t *testing.T, ts *httptest.Server, client *http.Client) {
	t.Helper()
	resp := postJSON(t, client, ts.URL+"/api/v1/auth/setup", map[string]string{
		"setup_token": "setup-token-123",
		"email":       "owner@example.com",
		"name":        "Owner",
		"password":    "a-very-strong-password-123",
	})
	resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("setup failed: %d", resp.StatusCode)
	}
}

func TestWindowsDesktopEnrollmentAndCapabilityGating(t *testing.T) {
	ts, client, _, _ := newTestServer(t)
	loginAsOwner(t, ts, client)

	tokResp := postJSON(t, client, ts.URL+"/api/v1/enrollment-tokens", map[string]any{"label": "Desktop 7600X", "expires_in_minutes": 15})
	var tok struct {
		Token string `json:"token"`
	}
	_ = json.NewDecoder(tokResp.Body).Decode(&tok)
	tokResp.Body.Close()

	// Power actions are enabled, but this host has no S3 sleep, so the agent
	// advertises restart/shutdown and omits sleep.
	caps := map[string]any{
		"actions":               []string{"ping_agent", "refresh_metrics", "lock_screen", "restart", "shutdown"},
		"power_actions_enabled": true,
		"metrics":               []string{"cpu", "memory", "disk", "uptime", "battery", "network"},
	}
	enrollResp := postJSON(t, &http.Client{}, ts.URL+"/api/v1/agent/enroll", map[string]any{
		"token":         tok.Token,
		"device_name":   "Windows Desktop (7600X)",
		"hostname":      "DESKTOP-7600X",
		"os":            "windows",
		"os_version":    "Windows 11 Pro 24H2 (build 26100.2605)",
		"arch":          "amd64",
		"cpu_model":     "AMD Ryzen 5 7600X 6-Core Processor",
		"mac_address":   "a8-a1-59-00-00-01",
		"form_factor":   "desktop",
		"agent_version": "0.2.0",
		"capabilities":  caps,
	})
	var enr struct {
		DeviceID   string `json:"device_id"`
		AgentToken string `json:"agent_token"`
	}
	_ = json.NewDecoder(enrollResp.Body).Decode(&enr)
	enrollResp.Body.Close()
	if enrollResp.StatusCode != http.StatusCreated {
		t.Fatalf("enroll: %d", enrollResp.StatusCode)
	}

	devResp, err := client.Get(ts.URL + "/api/v1/devices/" + enr.DeviceID)
	if err != nil {
		t.Fatal(err)
	}
	var det struct {
		Device model.Device `json:"device"`
	}
	_ = json.NewDecoder(devResp.Body).Decode(&det)
	devResp.Body.Close()
	if det.Device.Kind != "desktop" || det.Device.OS != "windows" {
		t.Fatalf("unexpected kind/os: %q/%q", det.Device.Kind, det.Device.OS)
	}
	if det.Device.WolSupported != model.WolUnknown || det.Device.WolNote == "" {
		t.Fatalf("WoL must start unverified with guidance, got %q %q", det.Device.WolSupported, det.Device.WolNote)
	}
	if det.Device.MACAddress != "A8:A1:59:00:00:01" {
		t.Fatalf("expected normalized MAC, got %q", det.Device.MACAddress)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/api/v1/agent/ws"
	conn, _, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{
		HTTPHeader: http.Header{"Authorization": []string{"Bearer " + enr.AgentToken}},
	})
	if err != nil {
		t.Fatalf("ws dial: %v", err)
	}
	defer conn.Close(websocket.StatusNormalClosure, "done")
	if _, _, err := conn.Read(ctx); err != nil { // welcome
		t.Fatal(err)
	}
	hb, _ := json.Marshal(map[string]any{"type": "heartbeat", "timestamp": time.Now().UTC(), "payload": map[string]any{
		"agent_version": "0.2.0", "hostname": "DESKTOP-7600X", "os": "windows", "arch": "amd64", "capabilities": caps,
	}})
	if err := conn.Write(ctx, websocket.MessageText, hb); err != nil {
		t.Fatal(err)
	}
	time.Sleep(50 * time.Millisecond)

	sleepResp := postJSON(t, client, ts.URL+"/api/v1/devices/"+enr.DeviceID+"/actions", map[string]any{"action_type": "sleep", "confirm": true})
	sleepResp.Body.Close()
	if sleepResp.StatusCode != http.StatusConflict {
		t.Fatalf("expected 409 for action the agent does not offer, got %d", sleepResp.StatusCode)
	}

	restartResp := postJSON(t, client, ts.URL+"/api/v1/devices/"+enr.DeviceID+"/actions", map[string]any{"action_type": "restart", "confirm": true})
	restartResp.Body.Close()
	if restartResp.StatusCode != http.StatusAccepted && restartResp.StatusCode != http.StatusOK {
		t.Fatalf("expected advertised restart to dispatch, got %d", restartResp.StatusCode)
	}
	// The agent must receive the action request over its WebSocket.
	_, frame, err := conn.Read(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(frame), `"action_request"`) || !strings.Contains(string(frame), `"restart"`) {
		t.Fatalf("expected restart action_request, got %s", frame)
	}
}

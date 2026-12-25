package api

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/vctr/compute-hub/services/core/internal/model"
)

func TestSessionsAndScopedFilesAPI(t *testing.T) {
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

	// Enroll a MacBook with one allowlisted file root and write enabled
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
			"actions":            []string{"ping_agent", "refresh_metrics"},
			"file_roots":         []map[string]any{{"id": "root_1", "label": "Projects", "read_only": false}},
			"file_write_enabled": true,
			"metrics":            []string{"cpu", "memory"},
		},
	})
	var enrollData struct {
		DeviceID   string `json:"device_id"`
		AgentToken string `json:"agent_token"`
	}
	_ = json.NewDecoder(enrollResp.Body).Decode(&enrollData)
	enrollResp.Body.Close()

	// Set a Tailscale IP on the device
	reqPatch, _ := http.NewRequest(http.MethodPatch, ts.URL+"/api/v1/devices/"+enrollData.DeviceID, strings.NewReader(`{"tailscale_ip":"100.64.0.42"}`))
	reqPatch.Header.Set("Content-Type", "application/json")
	pResp, err := client.Do(reqPatch)
	if err != nil {
		t.Fatal(err)
	}
	pResp.Body.Close()

	// 1. Remote desktop launchers return honest SSH + macOS VNC links
	rdResp, err := client.Get(ts.URL + "/api/v1/devices/" + enrollData.DeviceID + "/remote-desktop")
	if err != nil {
		t.Fatal(err)
	}
	var rdData struct {
		Launchers []struct {
			Kind      string `json:"kind"`
			Available bool   `json:"available"`
			URI       string `json:"uri"`
		} `json:"launchers"`
	}
	_ = json.NewDecoder(rdResp.Body).Decode(&rdData)
	rdResp.Body.Close()
	if len(rdData.Launchers) < 2 || rdData.Launchers[1].Kind != "vnc" || rdData.Launchers[1].URI != "vnc://100.64.0.42" {
		t.Fatalf("unexpected launchers: %+v", rdData.Launchers)
	}

	// 2. Public IP target rejected by SSRF guard
	badHost := postJSON(t, client, ts.URL+"/api/v1/devices/"+enrollData.DeviceID+"/sessions", map[string]any{
		"kind":        "vnc",
		"target_host": "8.8.8.8",
	})
	badHost.Body.Close()
	if badHost.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for public IP, got %d", badHost.StatusCode)
	}

	// 3. Valid VNC launch recorded and returned in GET /api/v1/sessions
	vncResp := postJSON(t, client, ts.URL+"/api/v1/devices/"+enrollData.DeviceID+"/sessions", map[string]any{
		"kind": "vnc",
	})
	vncResp.Body.Close()
	if vncResp.StatusCode != http.StatusCreated {
		t.Fatalf("expected 201 for vnc launch, got %d", vncResp.StatusCode)
	}

	listSess, err := client.Get(ts.URL + "/api/v1/sessions")
	if err != nil {
		t.Fatal(err)
	}
	var sessData struct {
		Sessions []model.RemoteSession `json:"sessions"`
	}
	_ = json.NewDecoder(listSess.Body).Decode(&sessData)
	listSess.Body.Close()
	if len(sessData.Sessions) != 1 || sessData.Sessions[0].Kind != "vnc" {
		t.Fatalf("unexpected sessions: %+v", sessData.Sessions)
	}

	// 4. Connect a mock agent WS that answers file_request frames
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

	sampleText := []byte("hello from macbook")
	sampleSum := sha256.Sum256(sampleText)
	sampleSHA := hex.EncodeToString(sampleSum[:])

	go func() {
		for {
			_, data, err := conn.Read(ctx)
			if err != nil {
				return
			}
			var env model.AgentEnvelope
			if json.Unmarshal(data, &env) != nil || env.Type != "file_request" {
				continue
			}
			var freq model.FileRequestPayload
			_ = json.Unmarshal(env.Payload, &freq)
			var fresp model.FileResponsePayload
			switch freq.Op {
			case "list":
				fresp = model.FileResponsePayload{
					OK:      true,
					RootID:  freq.RootID,
					RelPath: freq.RelPath,
					Entries: []model.FileEntry{{Name: "notes.txt", RelPath: "notes.txt", Size: int64(len(sampleText)), ModTime: time.Now().UTC(), Mode: "-rw-------"}},
				}
				if freq.RelPath == "empty" {
					fresp.Entries = nil
				}
			case "read":
				fresp = model.FileResponsePayload{
					OK:         true,
					RootID:     freq.RootID,
					RelPath:    freq.RelPath,
					Name:       "notes.txt",
					Size:       int64(len(sampleText)),
					SHA256:     sampleSHA,
					IsText:     true,
					DataBase64: base64.StdEncoding.EncodeToString(sampleText),
				}
			case "write":
				fresp = model.FileResponsePayload{
					OK:      true,
					RootID:  freq.RootID,
					RelPath: freq.RelPath,
					Name:    "up.txt",
					Size:    int64(len(sampleText)),
					SHA256:  freq.ExpectedSHA,
				}
			}
			raw, _ := json.Marshal(fresp)
			frame, _ := json.Marshal(map[string]any{"type": "file_response", "id": env.ID, "timestamp": time.Now().UTC(), "payload": json.RawMessage(raw)})
			_ = conn.Write(ctx, websocket.MessageText, frame)
		}
	}()
	time.Sleep(50 * time.Millisecond)

	// List files
	flResp, err := client.Get(ts.URL + "/api/v1/devices/" + enrollData.DeviceID + "/files?root=root_1")
	if err != nil {
		t.Fatal(err)
	}
	var flData struct {
		Entries []model.FileEntry `json:"entries"`
	}
	_ = json.NewDecoder(flResp.Body).Decode(&flData)
	flResp.Body.Close()
	if flResp.StatusCode != http.StatusOK || len(flData.Entries) != 1 || flData.Entries[0].Name != "notes.txt" {
		t.Fatalf("unexpected file list: status=%d entries=%+v", flResp.StatusCode, flData.Entries)
	}

	// An empty folder is an empty array, never null
	emResp, err := client.Get(ts.URL + "/api/v1/devices/" + enrollData.DeviceID + "/files?root=root_1&path=empty")
	if err != nil {
		t.Fatal(err)
	}
	var emData map[string]json.RawMessage
	_ = json.NewDecoder(emResp.Body).Decode(&emData)
	emResp.Body.Close()
	if emResp.StatusCode != http.StatusOK || string(emData["entries"]) != "[]" {
		t.Fatalf("empty folder: status=%d entries=%s", emResp.StatusCode, emData["entries"])
	}

	// Preview text file
	prResp, err := client.Get(ts.URL + "/api/v1/devices/" + enrollData.DeviceID + "/files/content?root=root_1&path=notes.txt")
	if err != nil {
		t.Fatal(err)
	}
	var prData struct {
		Text   string `json:"text"`
		SHA256 string `json:"sha256"`
	}
	_ = json.NewDecoder(prResp.Body).Decode(&prData)
	prResp.Body.Close()
	if prResp.StatusCode != http.StatusOK || prData.Text != "hello from macbook" || prData.SHA256 != sampleSHA {
		t.Fatalf("unexpected preview: status=%d data=%+v", prResp.StatusCode, prData)
	}

	// Download attachment with X-Content-SHA256
	dlResp, err := client.Get(ts.URL + "/api/v1/devices/" + enrollData.DeviceID + "/files/content?root=root_1&path=notes.txt&download=1")
	if err != nil {
		t.Fatal(err)
	}
	dlBytes, _ := io.ReadAll(dlResp.Body)
	dlResp.Body.Close()
	if string(dlBytes) != "hello from macbook" || dlResp.Header.Get("X-Content-SHA256") != sampleSHA {
		t.Fatalf("unexpected download: body=%q sha=%q", string(dlBytes), dlResp.Header.Get("X-Content-SHA256"))
	}

	// Upload file
	upResp := postJSON(t, client, ts.URL+"/api/v1/devices/"+enrollData.DeviceID+"/files/upload", map[string]any{
		"root_id":         "root_1",
		"rel_path":        "up.txt",
		"data_base64":     base64.StdEncoding.EncodeToString(sampleText),
		"expected_sha256": sampleSHA,
	})
	upResp.Body.Close()
	if upResp.StatusCode != http.StatusCreated {
		t.Fatalf("expected 201 for upload, got %d", upResp.StatusCode)
	}
}

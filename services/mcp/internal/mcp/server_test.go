package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestMCPReadOnlyByDefaultAndMutationsOptIn(t *testing.T) {
	var seenAuth, seenClient string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenAuth = r.Header.Get("Authorization")
		seenClient = r.Header.Get("X-Compute-Hub-Client")
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/devices":
			_, _ = w.Write([]byte(`{"devices":[{"id":"dev_mac","name":"MacBook Pro M4 Pro","status":"online"}]}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/devices/dev_mac/wake":
			w.WriteHeader(http.StatusAccepted)
			_, _ = w.Write([]byte(`{"wake_request":{"status":"sent"}}`))
		default:
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":{"code":"not_found","message":"not found"}}`))
		}
	}))
	defer ts.Close()

	// 1. Read-only mode (default)
	ro := NewServer(Config{ServerURL: ts.URL, Token: "chm_testtoken", AllowMutations: false}, nil)
	listResp := ro.HandleRequest(context.Background(), rpcRequest{
		JSONRPC: "2.0",
		ID:      json.RawMessage(`1`),
		Method:  "tools/list",
	})
	resMap := listResp.Result.(map[string]any)
	tools := resMap["tools"].([]toolDef)
	for _, td := range tools {
		if td.Name == "wake_device" || td.Name == "run_device_action" || td.Name == "run_workflow" {
			t.Fatalf("mutating tool %s must not be exposed in read-only mode", td.Name)
		}
	}

	// Direct call to mutating tool must fail cleanly
	callBlocked := ro.HandleRequest(context.Background(), rpcRequest{
		JSONRPC: "2.0",
		ID:      json.RawMessage(`2`),
		Method:  "tools/call",
		Params:  json.RawMessage(`{"name":"wake_device","arguments":{"device_id":"dev_mac"}}`),
	})
	if !callBlocked.Result.(map[string]any)["isError"].(bool) {
		t.Fatal("expected wake_device to return isError=true when allow-mutations=false")
	}

	// Read tool succeeds and sends Bearer token + X-Compute-Hub-Client: mcp
	callRead := ro.HandleRequest(context.Background(), rpcRequest{
		JSONRPC: "2.0",
		ID:      json.RawMessage(`3`),
		Method:  "tools/call",
		Params:  json.RawMessage(`{"name":"list_devices","arguments":{}}`),
	})
	if callRead.Result.(map[string]any)["isError"].(bool) {
		t.Fatalf("expected list_devices to succeed, got %+v", callRead.Result)
	}
	if seenAuth != "Bearer chm_testtoken" || seenClient != "mcp" {
		t.Fatalf("unexpected headers auth=%q client=%q", seenAuth, seenClient)
	}

	// 2. Opt-in mutating mode over stdio stream
	rw := NewServer(Config{ServerURL: ts.URL, Token: "chm_testtoken", AllowMutations: true}, nil)
	in := strings.NewReader(
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}` + "\n" +
			`{"jsonrpc":"2.0","method":"notifications/initialized"}` + "\n" +
			`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"wake_device","arguments":{"device_id":"dev_mac"}}}` + "\n",
	)
	var out bytes.Buffer
	if err := rw.ServeStdio(context.Background(), in, &out); err != nil {
		t.Fatalf("ServeStdio failed: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("expected 2 JSON-RPC responses (no reply for notification), got %d: %s", len(lines), out.String())
	}
	if !strings.Contains(lines[1], `\"sent\"`) || strings.Contains(lines[1], `"isError":true`) {
		t.Fatalf("unexpected wake response: %s", lines[1])
	}
}

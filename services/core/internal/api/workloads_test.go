package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/vctr/compute-hub/services/core/internal/model"
	"github.com/vctr/compute-hub/services/core/internal/workloads"
)

func sendAs(t *testing.T, client *http.Client, method, url, bearer string, body any) *http.Response {
	t.Helper()
	b, _ := json.Marshal(body)
	req, _ := http.NewRequest(method, url, bytes.NewReader(b))
	req.Header.Set("Content-Type", "application/json")
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	res, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

// fakeSide is one of the two agents of a device: it keeps what it was told and
// answers questions.
type fakeSide struct {
	testAgent
	mu     sync.Mutex
	list   []workloads.Workload
	types  []string
	answer func(kind string, params json.RawMessage) any
}

func (f *fakeSide) listen() {
	for {
		_, data, err := f.conn.Read(context.Background())
		if err != nil {
			return
		}
		var m struct {
			Type, ID string
			Payload  struct {
				Kind      string
				Params    json.RawMessage
				Workloads []workloads.Workload
			}
		}
		if json.Unmarshal(data, &m) != nil {
			continue
		}
		f.mu.Lock()
		f.types = append(f.types, m.Type+m.Payload.Kind)
		if m.Type == "workloads" {
			f.list = m.Payload.Workloads
		}
		f.mu.Unlock()
		if m.Type == "info_request" && f.answer != nil {
			b, _ := json.Marshal(map[string]any{"type": "info_response", "id": m.ID, "payload": f.answer(m.Payload.Kind, m.Payload.Params)})
			_ = f.conn.Write(context.Background(), websocket.MessageText, b)
		}
	}
}

func (f *fakeSide) told() []workloads.Workload {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.list
}

func dialWorkloads(ts *httptest.Server, path, token string) (*websocket.Conn, int) {
	conn, res, err := websocket.Dial(context.Background(), "ws"+strings.TrimPrefix(ts.URL, "http")+path,
		&websocket.DialOptions{HTTPHeader: http.Header{"Authorization": {"Bearer " + token}}})
	if err != nil {
		return nil, res.StatusCode
	}
	return conn, 0
}

type workloadBench struct {
	*testing.T
	ts     *httptest.Server
	client *http.Client
	device testAgent
	url    string
	ports  func(json.RawMessage) any
}

func newWorkloadBench(t *testing.T) *workloadBench {
	ts, client, _, _ := newTestServer(t)
	loginAsOwner(t, ts, client)
	b := &workloadBench{T: t, ts: ts, client: client}
	b.device = enrollAndConnect(t, ts, client, "server", map[string]any{"workloads": true})
	management := &fakeSide{testAgent: b.device, answer: func(kind string, params json.RawMessage) any {
		if kind != "workload_ports" {
			t.Errorf("the management agent was asked %q", kind)
		}
		return b.ports(params)
	}}
	b.ports = func(json.RawMessage) any { return map[string]any{"host": "server.example.ts.net", "ports": []any{}} }
	go management.listen()
	b.url = ts.URL + "/api/v1/devices/" + b.device.deviceID + "/workloads"
	return b
}

func (b *workloadBench) setupToken() string {
	b.Helper()
	var out struct{ Token, Command string }
	decodeBody(b.T, sendAs(b.T, b.client, "POST", b.url+"/setup", "", nil), http.StatusCreated, &out)
	return out.Token
}

func (b *workloadBench) enroll() *fakeSide {
	b.Helper()
	var out struct {
		AgentToken string `json:"agent_token"`
		DeviceID   string `json:"device_id"`
	}
	decodeBody(b.T, sendAs(b.T, http.DefaultClient, "POST", b.ts.URL+"/api/v1/agent/workloads/enroll", b.device.token, map[string]string{"token": b.setupToken()}), http.StatusCreated, &out)
	conn, status := dialWorkloads(b.ts, "/api/v1/agent/workloads/ws", out.AgentToken)
	if conn == nil {
		b.Fatal("the workload agent could not connect:", status)
	}
	b.Cleanup(func() { _ = conn.CloseNow() })
	side := &fakeSide{testAgent: testAgent{deviceID: out.DeviceID, token: out.AgentToken, conn: conn}}
	go side.listen()
	return side
}

type listed struct {
	Account   workloadAccountView
	Workloads []workloadView
}

func (b *workloadBench) list() (out listed) {
	b.Helper()
	decodeBody(b.T, sendAs(b.T, b.client, "GET", b.url, "", nil), http.StatusOK, &out)
	return out
}

func report(memoryMB int, states ...map[string]any) map[string]any {
	return map[string]any{"agent_version": "0.3.0", "runtime": "podman 5.7.0", "memory_mb": memoryMB, "cpus": 8, "workloads": append([]map[string]any{}, states...)}
}

func TestSecondIdentityIsNotADevice(t *testing.T) {
	b := newWorkloadBench(t)
	enroll := b.ts.URL + "/api/v1/agent/workloads/enroll"

	// A token for the workload account enrolls no device, and the other way around.
	token := b.setupToken()
	decodeBody(t, sendAs(t, http.DefaultClient, "POST", b.ts.URL+"/api/v1/agent/enroll", "", map[string]any{"token": token, "device_name": "x"}), http.StatusUnauthorized, nil)
	var device struct{ Token string }
	decodeBody(t, sendAs(t, b.client, "POST", b.ts.URL+"/api/v1/enrollment-tokens", "", map[string]any{"device_id": b.device.deviceID}), http.StatusCreated, &device)
	decodeBody(t, sendAs(t, http.DefaultClient, "POST", enroll, b.device.token, map[string]string{"token": device.Token}), http.StatusUnauthorized, nil)
	// It needs the management agent of the same device.
	other := enrollAndConnect(t, b.ts, b.client, "other", nil)
	decodeBody(t, sendAs(t, http.DefaultClient, "POST", enroll, "", map[string]string{"token": token}), http.StatusUnauthorized, nil)
	decodeBody(t, sendAs(t, http.DefaultClient, "POST", enroll, other.token, map[string]string{"token": token}), http.StatusUnauthorized, nil)

	decodeBody(t, sendAs(t, http.DefaultClient, "POST", enroll, b.device.token, map[string]string{"token": token}), http.StatusCreated, nil)
	decodeBody(t, sendAs(t, http.DefaultClient, "POST", enroll, b.device.token, map[string]string{"token": token}), http.StatusUnauthorized, nil)

	side := b.enroll()
	if side.deviceID != b.device.deviceID {
		t.Fatal("the account belongs to another device")
	}
	var devices struct{ Devices []model.Device }
	decodeBody(t, sendAs(t, b.client, "GET", b.ts.URL+"/api/v1/devices", "", nil), http.StatusOK, &devices)
	if len(devices.Devices) != 2 {
		t.Fatalf("%d devices, want the two that were enrolled", len(devices.Devices))
	}

	// Each identity only gets through its own door.
	if conn, status := dialWorkloads(b.ts, "/api/v1/agent/ws", side.token); conn != nil || status != http.StatusUnauthorized {
		t.Fatal("the workload token opened the management connection:", status)
	}
	if conn, status := dialWorkloads(b.ts, "/api/v1/agent/workloads/ws", b.device.token); conn != nil || status != http.StatusUnauthorized {
		t.Fatal("the management token opened the workload connection:", status)
	}
	decodeBody(t, sendAs(t, http.DefaultClient, "GET", b.ts.URL+"/api/v1/agent/security", side.token, nil), http.StatusUnauthorized, nil)
	decodeBody(t, sendAs(t, http.DefaultClient, "POST", b.ts.URL+"/api/v1/agent/workloads/removed", side.token, nil), http.StatusUnauthorized, nil)
	// No release is published here, but the door is open.
	decodeBody(t, sendAs(t, http.DefaultClient, "GET", b.ts.URL+"/api/v1/agent/releases/manifest", side.token, nil), http.StatusNotFound, nil)

	// What the workload agent says about the device is ignored.
	side.send(t, "heartbeat", "", map[string]any{"hostname": "taken-over"})
	side.send(t, "prepare_sleep", "", nil)
	if dev, _ := getDevice(t, b.client, b.ts, b.device.deviceID); dev.Hostname == "taken-over" || dev.Status != model.StatusOnline {
		t.Fatalf("%+v", dev)
	}
}

func TestWorkloadFromInstallToRemoval(t *testing.T) {
	b := newWorkloadBench(t)
	install := map[string]any{"template": "minecraft", "options": map[string]string{"players": "Ann"}, "accept_license": true}
	decodeBody(t, sendAs(t, b.client, "POST", b.url, "", install), http.StatusConflict, nil) // not set up

	b.ports = func(params json.RawMessage) any {
		var p struct{ Ports []workloads.Access }
		_ = json.Unmarshal(params, &p)
		out := []workloads.PortResult{}
		for _, a := range p.Ports {
			if a.Host < workloads.PortMin || a.Host > workloads.PortMax {
				t.Errorf("asked to open %+v", a)
			}
			out = append(out, workloads.PortResult{Port: a.Port})
		}
		return map[string]any{"host": "server.example.ts.net", "ports": out}
	}
	side := b.enroll()
	side.send(t, "workloads_state", "", report(4096))
	if got := b.list().Account; !got.SetUp || !got.Allowed || !got.Online || got.MemoryMB != 4096 {
		t.Fatalf("%+v", got)
	}

	decodeBody(t, sendAs(t, b.client, "POST", b.url, "", map[string]any{"template": "minecraft", "options": map[string]string{"players": "Ann"}}), http.StatusBadRequest, nil)                                            // license
	decodeBody(t, sendAs(t, b.client, "POST", b.url, "", map[string]any{"template": "minecraft", "options": map[string]string{"players": "Ann", "memory_mb": "8192"}, "accept_license": true}), http.StatusConflict, nil) // no room
	var made struct{ Workload workloadView }
	decodeBody(t, sendAs(t, b.client, "POST", b.url, "", install), http.StatusAccepted, &made)
	id := made.Workload.ID
	decodeBody(t, sendAs(t, b.client, "POST", b.url, "", install), http.StatusConflict, nil) // no room for a second one
	soon(t, "the agent gets the workload", func() bool { l := side.told(); return len(l) == 1 && l[0].Wanted == "running" })
	if err := side.told()[0].Validate(); err != nil {
		t.Fatal(err)
	}
	if got := b.list().Workloads[0]; got.State != "pending" {
		t.Fatalf("nobody confirmed it yet: %+v", got)
	}

	side.send(t, "workloads_state", "", report(4096, map[string]any{"id": id, "revision": 1, "state": "running", "memory_bytes": 1 << 30}))
	soon(t, "it runs and its port is open", func() bool {
		w := b.list().Workloads[0]
		return w.State == "running" && w.Access[0].Open && w.Access[0].Address == "server.example.ts.net" && w.Access[0].Port == 25565
	})

	one := b.url + "/" + id
	side.answer = func(kind string, _ json.RawMessage) any { return map[string]any{"lines": []string{"Done!", kind}} }
	var logs struct{ Lines []string }
	decodeBody(t, sendAs(t, b.client, "GET", one+"/logs", "", nil), http.StatusOK, &logs)
	if len(logs.Lines) != 2 || logs.Lines[1] != "workload_logs" {
		t.Fatal(logs)
	}
	decodeBody(t, sendAs(t, b.client, "GET", one+"/logs?container=other", "", nil), http.StatusNotFound, nil)

	decodeBody(t, sendAs(t, b.client, "PUT", one+"/state", "", map[string]any{"wanted": "stopped"}), http.StatusBadRequest, nil)
	decodeBody(t, sendAs(t, b.client, "PUT", one+"/state", "", map[string]any{"wanted": "removed", "confirm": true}), http.StatusBadRequest, nil)
	decodeBody(t, sendAs(t, b.client, "PUT", one+"/state", "", map[string]any{"wanted": "stopped", "confirm": true}), http.StatusAccepted, nil)
	soon(t, "the agent is told to stop", func() bool { l := side.told(); return l[0].Wanted == "stopped" && l[0].Revision == 2 })
	// An old report says nothing about the new wish.
	if got := b.list().Workloads[0].State; got != "pending" {
		t.Fatal(got)
	}
	soon(t, "the port is closed", func() bool { return !b.list().Workloads[0].Access[0].Open })

	decodeBody(t, sendAs(t, b.client, "DELETE", one, "", map[string]any{"delete_data": true}), http.StatusBadRequest, nil)
	decodeBody(t, sendAs(t, b.client, "DELETE", one, "", map[string]any{"confirm": true}), http.StatusAccepted, nil)
	soon(t, "the agent is told to remove it", func() bool { l := side.told(); return l[0].Wanted == "removed" && !l[0].DeleteData })
	decodeBody(t, sendAs(t, b.client, "PUT", one+"/state", "", map[string]any{"wanted": "running"}), http.StatusConflict, nil)
	side.send(t, "workloads_state", "", report(4096, map[string]any{"id": id, "revision": 1, "state": "removed"}))
	if len(b.list().Workloads) != 1 {
		t.Fatal("an answer to an older wish removed it")
	}
	side.send(t, "workloads_state", "", report(4096, map[string]any{"id": id, "revision": 3, "state": "removed"}))
	soon(t, "it is gone", func() bool { return len(b.list().Workloads) == 0 })
}

func TestTurningWorkloadsOffClosesThePorts(t *testing.T) {
	b := newWorkloadBench(t)
	asked := make(chan int, 20)
	b.ports = func(params json.RawMessage) any {
		var p struct{ Ports []workloads.Access }
		_ = json.Unmarshal(params, &p)
		asked <- len(p.Ports)
		return workloads.OpenPorts{}
	}
	next := func(want int) {
		t.Helper()
		select {
		case got := <-asked:
			if got != want {
				t.Fatalf("%d ports, want %d", got, want)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("the agent was not asked")
		}
	}
	side := b.enroll()
	next(0)
	side.send(t, "workloads_state", "", report(8192))
	install := map[string]any{"template": "minecraft", "options": map[string]string{"players": "Ann"}, "accept_license": true}
	decodeBody(t, sendAs(t, b.client, "POST", b.url, "", install), http.StatusAccepted, nil)
	next(1)
	// The agent comes back after "configure --allow-workloads=false".
	b.device.send(t, "heartbeat", "", map[string]any{"agent_version": "0.3.0", "capabilities": map[string]any{"workloads": false}})
	next(0)
	decodeBody(t, sendAs(t, b.client, "POST", b.url, "", install), http.StatusConflict, nil)
}

func TestWorkloadRights(t *testing.T) {
	b := newWorkloadBench(t)
	side := b.enroll()
	side.send(t, "workloads_state", "", report(8192))
	var made struct{ Workload workloadView }
	install := map[string]any{"template": "minecraft", "options": map[string]string{"players": "Ann"}, "accept_license": true}
	decodeBody(t, sendAs(t, b.client, "POST", b.url, "", install), http.StatusAccepted, &made)
	one := b.url + "/" + made.Workload.ID

	_, viewer := addUser(t, b.ts, b.client, "viewer@example.com", model.RoleViewer)
	_, operator := addUser(t, b.ts, b.client, "operator@example.com", model.RoleOperator)
	stop, remove := map[string]any{"wanted": "stopped", "confirm": true}, map[string]any{"confirm": true}
	for _, c := range []struct {
		who         *http.Client
		method, url string
		body        any
		want        int
	}{
		{viewer, "GET", b.url, nil, http.StatusOK},
		{viewer, "GET", one + "/logs", nil, http.StatusForbidden},
		{viewer, "PUT", one + "/state", stop, http.StatusForbidden},
		{operator, "POST", b.url, install, http.StatusForbidden},
		{operator, "POST", b.url + "/setup", nil, http.StatusForbidden},
		{operator, "POST", b.url + "/revoke", remove, http.StatusForbidden},
		{operator, "DELETE", one, remove, http.StatusForbidden},
		{operator, "PUT", one + "/state", stop, http.StatusAccepted},
		{&http.Client{}, "GET", b.url, nil, http.StatusUnauthorized},
	} {
		decodeBody(t, sendAs(t, c.who, c.method, c.url, "", c.body), c.want, nil)
	}
	// API tokens (and with them the MCP server) have no way in.
	var api struct{ Token string }
	decodeBody(t, sendAs(t, b.client, "POST", b.ts.URL+"/api/v1/api-tokens", "", map[string]any{"name": "t", "role": "admin", "scopes": []string{"read:devices", "write:actions"}, "password": ownerPassword}), http.StatusCreated, &api)
	decodeBody(t, sendAs(t, &http.Client{}, "GET", b.url, api.Token, nil), http.StatusUnauthorized, nil)
	decodeBody(t, sendAs(t, &http.Client{}, "PUT", one+"/state", api.Token, stop), http.StatusUnauthorized, nil)

	// An access rule takes the right to start and stop away.
	decodeBody(t, sendAs(t, b.client, "POST", b.ts.URL+"/api/v1/security/access", "", map[string]any{"role": "operator", "denied": []string{"services"}}), http.StatusCreated, nil)
	decodeBody(t, sendAs(t, operator, "PUT", one+"/state", "", stop), http.StatusForbidden, nil)
}

func TestWorkloadAccountCanBeTakenAway(t *testing.T) {
	b := newWorkloadBench(t)
	side := b.enroll()
	side.send(t, "workloads_state", "", report(8192))
	install := map[string]any{"template": "minecraft", "options": map[string]string{"players": "Ann"}, "accept_license": true}
	decodeBody(t, sendAs(t, b.client, "POST", b.url, "", install), http.StatusAccepted, nil)

	decodeBody(t, sendAs(t, b.client, "POST", b.url+"/revoke", "", nil), http.StatusBadRequest, nil)
	decodeBody(t, sendAs(t, b.client, "POST", b.url+"/revoke", "", map[string]any{"confirm": true}), http.StatusNoContent, nil)
	if conn, status := dialWorkloads(b.ts, "/api/v1/agent/workloads/ws", side.token); conn != nil || status != http.StatusUnauthorized {
		t.Fatal("the revoked token still works:", status)
	}
	if got := b.list(); got.Account.SetUp || got.Account.Online || got.Workloads[0].State != "unknown" {
		t.Fatalf("%+v", got)
	}
	if dev, _ := getDevice(t, b.client, b.ts, b.device.deviceID); dev.Status != model.StatusOnline {
		t.Fatal("the management agent was thrown out too")
	}

	// Setting it up again brings the workloads back.
	side = b.enroll()
	soon(t, "the workload is sent again", func() bool { return len(side.told()) == 1 })
	// The command on the device deleted the account.
	decodeBody(t, sendAs(t, http.DefaultClient, "POST", b.ts.URL+"/api/v1/agent/workloads/removed", b.device.token, nil), http.StatusNoContent, nil)
	if got := b.list(); got.Account.SetUp || len(got.Workloads) != 0 {
		t.Fatalf("%+v", got)
	}

	// Revoking the device means both identities.
	side = b.enroll()
	decodeBody(t, sendAs(t, b.client, "POST", b.ts.URL+"/api/v1/devices/"+b.device.deviceID+"/revoke-agent", "", map[string]any{"confirm": true}), http.StatusOK, nil)
	if conn, _ := dialWorkloads(b.ts, "/api/v1/agent/workloads/ws", side.token); conn != nil {
		t.Fatal("the workload account outlived its device's access")
	}
}

func TestSetupTokenExpires(t *testing.T) {
	b := newWorkloadBench(t)
	ctx := context.Background()
	raw, _, err := testServer.store.CreateWorkloadSetup(ctx, b.device.deviceID, -time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := testServer.store.EnrollWorkloads(ctx, b.device.deviceID, raw); err == nil {
		t.Fatal("an expired setup token worked")
	}
}

func TestOwnApplication(t *testing.T) {
	b := newWorkloadBench(t)
	digest := "@sha256:" + strings.Repeat("7", 64)
	app := func(password string) map[string]any {
		return map[string]any{
			"password": password, "name": "Notes",
			"containers": []map[string]any{
				{"name": "db", "image": "docker.io/library/postgres" + digest, "user": 999, "writable": true, "secrets": []map[string]string{{"env": "POSTGRES_PASSWORD", "name": "db"}}},
				{"name": "app", "image": "ghcr.io/example/notes" + digest, "ports": []map[string]int{{"container": 80}},
					"secrets": []map[string]string{{"env": "DB_PASSWORD", "name": "db"}, {"env": "KEY", "name": "key"}}},
			},
			"access":  []map[string]any{{"name": "Web page", "container": "app", "container_port": 80, "port": 8081, "web": true}},
			"secrets": map[string]string{"db": "", "key": "my own value"},
		}
	}
	own := b.url + "/own"
	side := b.enroll()
	var mu sync.Mutex
	stored, broken := map[string]string{}, true
	side.answer = func(kind string, params json.RawMessage) any {
		mu.Lock()
		defer mu.Unlock()
		switch kind {
		case "image_info":
			if strings.Contains(string(params), "missing") {
				return map[string]any{"error": "it does not exist or is private"}
			}
			return workloads.ImageInfo{Image: "docker.io/library/nginx" + digest, Root: true, Ports: []int{80}}
		case "workload_secrets":
			if broken {
				return map[string]any{"error": "podman did not store the secret db"}
			}
			var p struct{ Secrets map[string]string }
			_ = json.Unmarshal(params, &p)
			stored = p.Secrets
			return map[string]any{}
		}
		return map[string]any{"error": "unknown request"}
	}

	// The device has to allow it, whatever the administrator says.
	side.send(t, "workloads_state", "", report(4096))
	soon(t, "the account is ready", func() bool { return b.list().Account.MemoryMB == 4096 })
	decodeBody(t, sendAs(t, b.client, "POST", own, "", app("a-very-strong-password-123")), http.StatusConflict, nil)
	decodeBody(t, sendAs(t, b.client, "POST", b.url+"/image", "", map[string]string{"image": "nginx"}), http.StatusConflict, nil)
	rep := report(4096)
	rep["own_images"] = true
	side.send(t, "workloads_state", "", rep)
	soon(t, "the permission is shown", func() bool { return b.list().Account.OwnImages })

	var looked struct{ Image workloads.ImageInfo }
	decodeBody(t, sendAs(t, b.client, "POST", b.url+"/image", "", map[string]string{"image": "nginx"}), http.StatusOK, &looked)
	if !looked.Image.Root || looked.Image.Ports[0] != 80 {
		t.Fatalf("%+v", looked)
	}
	decodeBody(t, sendAs(t, b.client, "POST", b.url+"/image", "", map[string]string{"image": "missing"}), http.StatusBadRequest, nil)

	decodeBody(t, sendAs(t, b.client, "POST", own, "", app("wrong")), http.StatusForbidden, nil)
	_, operator := addUser(t, b.ts, b.client, "operator@example.com", model.RoleOperator)
	decodeBody(t, sendAs(t, operator, "POST", own, "", app("a-very-strong-password-123")), http.StatusForbidden, nil)
	decodeBody(t, sendAs(t, operator, "POST", b.url+"/image", "", map[string]string{"image": "nginx"}), http.StatusForbidden, nil)
	for name, secrets := range map[string]map[string]string{"missing": {"db": ""}, "unused": {"db": "", "key": "x", "more": "x"}} {
		bad := app("a-very-strong-password-123")
		bad["secrets"] = secrets
		if res := sendAs(t, b.client, "POST", own, "", bad); res.StatusCode != http.StatusBadRequest {
			t.Errorf("%s secret: %d", name, res.StatusCode)
		}
	}
	// Without its secrets on the device nothing is installed.
	decodeBody(t, sendAs(t, b.client, "POST", own, "", app("a-very-strong-password-123")), http.StatusBadGateway, nil)
	if len(b.list().Workloads) != 0 {
		t.Fatal("installed without its secrets")
	}
	mu.Lock()
	broken = false
	mu.Unlock()

	res := sendAs(t, b.client, "POST", own, "", app("a-very-strong-password-123"))
	var answer bytes.Buffer
	_, _ = answer.ReadFrom(res.Body)
	res.Body.Close()
	if res.StatusCode != http.StatusAccepted {
		t.Fatal(res.StatusCode, answer.String())
	}
	mu.Lock()
	made, given := stored["db"], stored["key"]
	mu.Unlock()
	if len(made) < 40 || given != "my own value" {
		t.Fatalf("%d characters made up, %q given", len(made), given)
	}
	soon(t, "the agent gets it", func() bool { return len(side.told()) == 1 })
	w := side.told()[0]
	if err := w.Validate(); err != nil || w.Containers[1].Ports[0].Host != workloads.PortMin || w.Containers[0].MemoryMB != 512 {
		t.Fatalf("%v %+v", err, w)
	}
	// Orbit keeps the names and never the values.
	list, _ := json.Marshal(b.list())
	sent, _ := json.Marshal(w)
	rows, err := testServer.store.ListWorkloads(context.Background(), b.device.deviceID)
	if err != nil {
		t.Fatal(err)
	}
	saved, _ := json.Marshal(rows)
	audit := sendAs(t, b.client, "GET", b.ts.URL+"/api/v1/audit-logs", "", nil)
	var log bytes.Buffer
	_, _ = log.ReadFrom(audit.Body)
	audit.Body.Close()
	if !strings.Contains(log.String(), "ghcr.io/example/notes") {
		t.Error("the audit log does not name the images")
	}
	for place, text := range map[string]string{"answer": answer.String(), "list": string(list), "specification": string(sent), "database": string(saved), "audit log": log.String()} {
		if strings.Contains(text, made) || strings.Contains(text, given) {
			t.Errorf("a secret is in the %s", place)
		}
	}

	// Changing it: what is left out stays, and secrets are only names.
	one := b.url + "/" + w.ID
	var full struct {
		Containers []map[string]any
		Access     []workloads.Way
	}
	decodeBody(t, sendAs(t, operator, "GET", one, "", nil), http.StatusForbidden, nil)
	decodeBody(t, sendAs(t, b.client, "GET", one, "", nil), http.StatusOK, &full)
	if len(full.Containers) != 2 || len(full.Access) != 1 || full.Access[0] != (workloads.Way{Name: "Web page", Container: "app", ContainerPort: 80, Port: 8081, Web: true}) {
		t.Fatalf("%+v", full)
	}
	full.Containers[1]["memory_mb"] = 1024
	full.Containers[1]["root"] = true
	change := map[string]any{"password": "wrong", "name": "Notes 2", "containers": full.Containers, "access": full.Access, "secrets": map[string]string{"key": "another value"}}
	decodeBody(t, sendAs(t, b.client, "PUT", one, "", change), http.StatusForbidden, nil)
	change["password"] = "a-very-strong-password-123"
	decodeBody(t, sendAs(t, b.client, "PUT", one, "", change), http.StatusAccepted, nil)
	soon(t, "the agent gets the change", func() bool { l := side.told(); return len(l) == 1 && l[0].Revision == 2 })
	w = side.told()[0]
	mu.Lock()
	defer mu.Unlock()
	if w.Edited != 2 || w.Name != "Notes 2" || w.Containers[1].MemoryMB != 1024 || w.Containers[1].Ports[0].Host != workloads.PortMin || len(stored) != 1 || stored["key"] != "another value" {
		t.Fatalf("%+v %+v", w, stored)
	}
	if list := b.list().Workloads[0].Containers; !w.Containers[1].Root || w.Containers[0].Root || !list[1].Root || list[0].Root {
		t.Errorf("root is not where it was allowed: %+v", list)
	}
	audit = sendAs(t, b.client, "GET", b.ts.URL+"/api/v1/audit-logs", "", nil)
	log.Reset()
	_, _ = log.ReadFrom(audit.Body)
	audit.Body.Close()
	if !strings.Contains(log.String(), "root_in_container") {
		t.Error("the audit log does not say which containers are root")
	}
}

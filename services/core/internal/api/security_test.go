package api

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/vctr/compute-hub/services/core/internal/model"
	"github.com/vctr/compute-hub/services/core/internal/security"
	"github.com/vctr/compute-hub/services/core/internal/store"
)

const (
	ownerPassword = "a-very-strong-password-123"
	keyA          = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIAABAgMEBQYHCAkKCwwNDg8QERITFBUWFxgZGhscHR4f laptop"
	keyB          = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIB8eHRwbGhkYFxYVFBMSERAPDg0MCwoJCAcGBQQDAgEA phone"
)

// fakeDevice plays an agent with a helper that knows only what matters here:
// it holds one unconfirmed change and forgets it when told to.
type fakeDevice struct {
	testAgent
	mu        sync.Mutex
	report    security.Report
	keys      []security.Key
	grants    []keyGrant
	pending   string
	actions   []string
	refuse    *security.HelperResponse
	unreached bool // a changed firewall blocks new connections to Orbit
	silent    bool // stops answering the helper commands after apply
}

func (d *fakeDevice) did() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return slices.Clone(d.actions)
}

func (d *fakeDevice) answer(kind string, params json.RawMessage) any {
	d.mu.Lock()
	defer d.mu.Unlock()
	status := func() *security.HelperStatus {
		st := *d.report.Helper.Status
		if d.pending != "" {
			st.Pending = &security.Pending{ChangeID: d.pending, Deadline: time.Now().Add(security.KeepWithin)}
		}
		return &st
	}
	switch kind {
	case "security":
		r := d.report
		r.Keys = append(slices.Clone(r.Keys), d.keys...)
		return map[string]any{"report": r}
	case "reach":
		if d.unreached && d.pending != "" {
			return map[string]any{"error": "this device cannot reach Orbit with a new connection"}
		}
		return map[string]any{"ok": true}
	case "ssh_keys":
		var p struct{ Grants []keyGrant }
		_ = json.Unmarshal(params, &p)
		d.grants, d.keys = p.Grants, nil
		for _, g := range p.Grants {
			k, err := parseKey(g.PublicKey)
			if err != nil {
				return map[string]any{"error": err.Error()}
			}
			d.keys = append(d.keys, security.Key{Type: k.Type, Fingerprint: k.Fingerprint, Managed: true})
		}
		return map[string]any{"keys": d.keys, "user": d.report.User}
	case "helper_status":
		return map[string]any{"response": security.HelperResponse{OK: true, Status: status()}}
	case "helper":
		var p struct{ Envelope security.Envelope }
		_ = json.Unmarshal(params, &p)
		raw, _ := base64.StdEncoding.DecodeString(p.Envelope.Payload)
		var cmd security.Command
		_ = json.Unmarshal(raw, &cmd)
		d.actions = append(d.actions, cmd.Action)
		if d.refuse != nil {
			return map[string]any{"response": d.refuse}
		}
		switch cmd.Action {
		case security.ActionApply, security.ActionRestore:
			d.pending = cmd.ChangeID
		case security.ActionKeep, security.ActionRollback:
			if d.pending != cmd.ChangeID {
				return map[string]any{"response": security.HelperResponse{Code: "not_pending"}}
			}
			if d.silent {
				return map[string]any{"error": "the helper does not answer"}
			}
			d.pending = ""
		}
		steps := []security.Step{{Setting: "Password login", From: "on", To: "off"}}
		return map[string]any{"response": security.HelperResponse{OK: true, Plan: &security.Plan{Steps: steps}, Status: status()}}
	}
	return map[string]any{"error": "unknown request"}
}

func newFakeDevice(t *testing.T, ts *httptest.Server, client *http.Client, name string, helper bool, caps map[string]any) *fakeDevice {
	t.Helper()
	all := map[string]any{"actions": []string{"ping_agent", "sleep", "service_restart"}, "security": true, "ssh_keys": true}
	for k, v := range caps {
		all[k] = v
	}
	d := &fakeDevice{testAgent: enrollAndConnect(t, ts, client, name, all)}
	on := true
	d.report = security.Report{OS: "linux", User: "sam",
		SSH:      &security.SSH{Installed: true, Running: true, Config: &security.SSHConfig{PasswordAuth: true, PubkeyAuth: true, RootLogin: "prohibit-password", Ports: []int{22}, MaxAuthTries: 6}},
		Firewall: &security.FirewallState{Engine: "ufw", Enabled: &on, DefaultInbound: "deny", Complete: true, Features: []string{"enable", "default", "rules"}},
	}
	if helper {
		d.report.Helper = security.Helper{Installed: true, Status: &security.HelperStatus{Version: "1", Enabled: true, Allow: []string{"ssh", "firewall"}, KeyID: testServer.keyID(),
			Backups: []security.Backup{{ID: "b1", Areas: []string{"ssh"}}}}}
	}
	req, _ := http.NewRequest(http.MethodPatch, ts.URL+"/api/v1/devices/"+d.deviceID, strings.NewReader(`{"tailscale_ip":"100.64.0.9"}`))
	res, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	decodeBody(t, res, http.StatusOK, nil)
	go func() {
		for {
			_, data, err := d.conn.Read(context.Background())
			if err != nil {
				return
			}
			var m struct {
				Type    string
				ID      string
				Payload struct {
					Kind   string
					Params json.RawMessage
				}
			}
			if json.Unmarshal(data, &m) != nil || m.Type != "info_request" {
				continue
			}
			b, _ := json.Marshal(map[string]any{"type": "info_response", "id": m.ID, "timestamp": time.Now().UTC(), "payload": d.answer(m.Payload.Kind, m.Payload.Params)})
			_ = d.conn.Write(context.Background(), websocket.MessageText, b)
		}
	}()
	return d
}

func call(t *testing.T, c *http.Client, method, url string, body any) *http.Response {
	t.Helper()
	b, _ := json.Marshal(body)
	req, _ := http.NewRequest(method, url, bytes.NewReader(b))
	res, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func soon(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for range 200 {
		if ok() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("did not happen: " + what)
}

// addUser makes an account and returns a browser signed in with it.
func addUser(t *testing.T, ts *httptest.Server, admin *http.Client, email string, role model.Role) (model.User, *http.Client) {
	t.Helper()
	var out struct{ User model.User }
	decodeBody(t, postJSON(t, admin, ts.URL+"/api/v1/users", map[string]any{"email": email, "role": role, "password": "another-long-password-1", "current_password": ownerPassword}), http.StatusCreated, &out)
	jar, _ := cookiejar.New(nil)
	c := &http.Client{Jar: jar, Timeout: 10 * time.Second}
	decodeBody(t, postJSON(t, c, ts.URL+"/api/v1/auth/login", map[string]string{"email": email, "password": "another-long-password-1"}), http.StatusOK, nil)
	return out.User, c
}

type securityBench struct {
	*testing.T
	ts     *httptest.Server
	client *http.Client
	store  *store.Store
	srv    *Server
	ssh    func(port int) error // whether signing in works
}

func newSecurityBench(t *testing.T) *securityBench {
	ts, client, _, st := newTestServer(t)
	loginAsOwner(t, ts, client)
	b := &securityBench{T: t, ts: ts, client: client, store: st, srv: testServer}
	b.srv.security.pause = time.Millisecond
	b.srv.security.dial = func(_ context.Context, _ string, port int, _ string, _ sshSigner) error {
		if b.ssh == nil {
			return nil
		}
		return b.ssh(port)
	}
	return b
}

func (b *securityBench) scan(d *fakeDevice) {
	b.Helper()
	decodeBody(b.T, postJSON(b.T, b.client, b.ts.URL+"/api/v1/devices/"+d.deviceID+"/security/scan", nil), http.StatusOK, nil)
}

var noPasswords = map[string]any{"ssh": map[string]any{"password_auth": false}}

func (b *securityBench) change(d *fakeDevice, body map[string]any, want int) model.SecurityChange {
	b.Helper()
	req := map[string]any{"change": noPasswords, "password": ownerPassword, "confirm": true}
	for k, v := range body {
		req[k] = v
	}
	var out struct{ Change model.SecurityChange }
	decodeBody(b.T, postJSON(b.T, b.client, b.ts.URL+"/api/v1/devices/"+d.deviceID+"/security/changes", req), want, &out)
	return out.Change
}

func (b *securityBench) waitFor(id, status string) model.SecurityChange {
	b.Helper()
	var c model.SecurityChange
	soon(b.T, "the change becomes "+status, func() bool {
		c, _ = b.store.SecurityChange(context.Background(), id)
		if !c.Open() && c.Status != status {
			b.Fatalf("change ended as %s (%s), want %s", c.Status, c.Message, status)
		}
		return c.Status == status
	})
	return c
}

func (b *securityBench) decide(c model.SecurityChange, what string, want int) {
	b.Helper()
	decodeBody(b.T, postJSON(b.T, b.client, b.ts.URL+"/api/v1/security/changes/"+c.ID+"/"+what, nil), want, nil)
}

func TestSecurityReportAndOverview(t *testing.T) {
	b := newSecurityBench(t)
	d := newFakeDevice(t, b.ts, b.client, "box", false, nil)
	b.scan(d)
	var over struct {
		Devices []securitySummary
		KeyID   string `json:"key_id"`
	}
	res, _ := b.client.Get(b.ts.URL + "/api/v1/security")
	decodeBody(t, res, http.StatusOK, &over)
	if len(over.Devices) != 1 || over.Devices[0].Grade == "" || over.Devices[0].Counts["high"] != 1 || over.Devices[0].Helper != "none" || len(over.KeyID) != 12 {
		t.Fatalf("overview %+v", over)
	}
	// A profile shows the difference without touching the device.
	decodeBody(t, call(t, b.client, http.MethodPut, b.ts.URL+"/api/v1/security/policies/baseline/devices", map[string]any{"device_ids": []string{d.deviceID}}), http.StatusNoContent, nil)
	var det struct {
		Drift []security.Step
		Fix   security.Change `json:"drift_fix"`
		Modes map[string]changeMode
	}
	res, _ = b.client.Get(b.ts.URL + "/api/v1/devices/" + d.deviceID + "/security")
	decodeBody(t, res, http.StatusOK, &det)
	if len(det.Drift) != 1 || det.Fix.SSH == nil || *det.Fix.SSH.PasswordAuth || det.Modes["ssh"].Mode != "none" {
		t.Fatalf("detail %+v", det)
	}
	if got := d.did(); len(got) != 0 {
		t.Fatalf("the device was changed: %v", got)
	}
	decodeBody(t, call(t, b.client, http.MethodDelete, b.ts.URL+"/api/v1/security/policies/baseline", nil), http.StatusConflict, nil)
}

func TestChangeIsVerifiedAndKept(t *testing.T) {
	b := newSecurityBench(t)
	d := newFakeDevice(t, b.ts, b.client, "box", true, nil)
	b.scan(d)
	b.change(d, map[string]any{"password": "wrong"}, http.StatusForbidden)
	b.change(d, map[string]any{"confirm": false}, http.StatusBadRequest)
	b.change(d, map[string]any{"change": map[string]any{}}, http.StatusBadRequest)
	b.change(d, map[string]any{"change": map[string]any{"ssh": map[string]any{"command": "rm"}}}, http.StatusBadRequest)
	if got := d.did(); len(got) != 0 {
		t.Fatalf("a refused request reached the device: %v", got)
	}
	c := b.change(d, nil, http.StatusAccepted)
	b.change(d, nil, http.StatusConflict) // one at a time
	c = b.waitFor(c.ID, model.ChangeConfirm)
	if len(c.Checks) != 4 || c.Checks[0].Result != "ok" || c.Checks[1].Result != "skipped" || c.Checks[3].Result != "ok" || len(c.Steps) != 1 {
		t.Fatalf("checks %+v", c.Checks)
	}
	b.decide(c, "keep", http.StatusOK)
	c = b.waitFor(c.ID, model.ChangeKept)
	b.decide(c, "undo", http.StatusConflict)
	if got := d.did(); !slices.Equal(got, []string{"apply", "keep"}) {
		t.Fatalf("commands %v", got)
	}
	// The key that tested the login is gone again.
	soon(t, "the test key is removed", func() bool {
		d.mu.Lock()
		defer d.mu.Unlock()
		return len(d.grants) == 0
	})
	logs, _ := b.store.ListAuditLogs(context.Background(), d.deviceID, "", 50)
	seen := []string{}
	for _, l := range logs {
		seen = append(seen, l.Action)
	}
	for _, want := range []string{"security.change_requested", "security.change_confirmed", "security.change_kept"} {
		if !slices.Contains(seen, want) {
			t.Errorf("%s is missing in the audit log %v", want, seen)
		}
	}
}

func TestChangeNeedsASecondWayIn(t *testing.T) {
	b := newSecurityBench(t)
	b.ssh = func(int) error { return errors.New("signing in on port 22 failed") }
	d := newFakeDevice(t, b.ts, b.client, "box", true, nil)
	b.scan(d)
	c := b.change(d, nil, http.StatusAccepted)
	b.waitFor(c.ID, model.ChangeRefused)
	if got := d.did(); len(got) != 0 {
		t.Fatalf("applied without a way back: %v", got)
	}
	// The terminal in Orbit is one, too.
	e := newFakeDevice(t, b.ts, b.client, "other", true, map[string]any{"terminal": true})
	b.scan(e)
	b.waitFor(b.change(e, nil, http.StatusAccepted).ID, model.ChangeConfirm)
}

// A login that works before but not after the change must be undone at once.
func TestLockoutIsUndone(t *testing.T) {
	b := newSecurityBench(t)
	d := newFakeDevice(t, b.ts, b.client, "box", true, map[string]any{"terminal": true})
	b.scan(d)
	b.ssh = func(port int) error {
		if port == 2222 {
			return errors.New("port 2222 does not answer")
		}
		return nil
	}
	c := b.change(d, map[string]any{"change": map[string]any{"ssh": map[string]any{"ports": []int{2222}}}}, http.StatusAccepted)
	c = b.waitFor(c.ID, model.ChangeUndone)
	if !strings.Contains(c.Message, "2222") || !slices.Equal(d.did(), []string{"apply", "rollback"}) {
		t.Fatalf("%s %v", c.Message, d.did())
	}

	// The same when the device cannot reach Orbit any more.
	d.mu.Lock()
	d.unreached, b.ssh, d.actions = true, nil, nil
	d.mu.Unlock()
	c = b.change(d, map[string]any{"change": map[string]any{"firewall": map[string]any{"default_inbound": "deny"}}}, http.StatusAccepted)
	b.waitFor(c.ID, model.ChangeUndone)
}

func TestRefusedAndUnconfirmedChanges(t *testing.T) {
	b := newSecurityBench(t)
	d := newFakeDevice(t, b.ts, b.client, "box", true, nil)
	b.scan(d)
	d.refuse = &security.HelperResponse{Code: "lockout", Message: "Nobody could sign in any more."}
	c := b.waitFor(b.change(d, nil, http.StatusAccepted).ID, model.ChangeRefused)
	if c.Message != d.refuse.Message {
		t.Fatalf("message %q", c.Message)
	}
	var plan struct{ Refusal struct{ Code string } }
	decodeBody(t, postJSON(t, b.client, b.ts.URL+"/api/v1/devices/"+d.deviceID+"/security/plan", map[string]any{"change": noPasswords}), http.StatusOK, &plan)
	if plan.Refusal.Code != "lockout" {
		t.Fatal("the plan hides that the helper refuses")
	}

	d.mu.Lock()
	d.refuse = nil
	d.mu.Unlock()
	c = b.waitFor(b.change(d, nil, http.StatusAccepted).ID, model.ChangeConfirm)
	b.srv.settleChanges(context.Background(), time.Now()) // still in time
	b.waitFor(c.ID, model.ChangeConfirm)
	late := time.Now().Add(security.KeepWithin + time.Minute)
	b.srv.settleChanges(context.Background(), late) // the helper still holds it
	b.waitFor(c.ID, model.ChangeConfirm)
	d.mu.Lock()
	d.pending = ""
	d.mu.Unlock()
	b.srv.settleChanges(context.Background(), late)
	b.waitFor(c.ID, model.ChangeUndone)
	b.decide(c, "keep", http.StatusConflict)

	// Confirming too late does not pretend that the change is there.
	c = b.waitFor(b.change(d, nil, http.StatusAccepted).ID, model.ChangeConfirm)
	d.mu.Lock()
	d.pending = ""
	d.mu.Unlock()
	b.decide(c, "keep", http.StatusOK)
	b.waitFor(c.ID, model.ChangeUndone)
}

func TestServerRestartDuringAChange(t *testing.T) {
	b := newSecurityBench(t)
	d := newFakeDevice(t, b.ts, b.client, "box", true, nil)
	ctx, until := context.Background(), time.Now().Add(time.Minute)
	add := func(id, status, mode string) {
		if _, err := b.store.CreateSecurityChange(ctx, model.SecurityChange{ID: id, DeviceID: d.deviceID, Kind: "change", Mode: mode, Status: status, Deadline: &until}); err != nil {
			t.Fatal(err)
		}
	}
	add("a", model.ChangeChecking, "helper")
	add("b", model.ChangeApplying, "helper")
	add("c", model.ChangeConfirm, "helper")
	add("d", model.ChangeWaiting, "manual")
	b.srv.recoverChanges(ctx)
	for id, want := range map[string]string{"a": model.ChangeRefused, "b": model.ChangeVerifying, "c": model.ChangeConfirm, "d": model.ChangeWaiting} {
		if c, _ := b.store.SecurityChange(ctx, id); c.Status != want {
			t.Errorf("%s is %s, want %s", id, c.Status, want)
		}
	}
}

func publishHelper(t *testing.T) {
	t.Helper()
	dir := filepath.Join(testReleaseDir, "helper")
	if err := os.MkdirAll(filepath.Join(dir, "linux-amd64"), 0o755); err != nil {
		t.Fatal(err)
	}
	for name, text := range map[string]string{
		"manifest.json": `{"version":"1.0.0","artifacts":[{"os":"linux","arch":"amd64","name":"orbit-helper"}]}`, "manifest.sig": "c2ln", "linux-amd64/orbit-helper": "program",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func TestChangeByHand(t *testing.T) {
	b := newSecurityBench(t)
	publishHelper(t)
	d := newFakeDevice(t, b.ts, b.client, "box", false, nil)
	other := newFakeDevice(t, b.ts, b.client, "other", false, nil)
	b.scan(d)
	agent := func(a *fakeDevice, method, path string, body any, want int, out any) {
		t.Helper()
		raw, _ := json.Marshal(body)
		req, _ := http.NewRequest(method, b.ts.URL+"/api/v1/agent"+path, bytes.NewReader(raw))
		req.Header.Set("Authorization", "Bearer "+a.token)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		decodeBody(t, res, want, out)
	}
	c := b.change(d, nil, http.StatusAccepted)
	if c.Mode != "manual" || c.Status != model.ChangeWaiting {
		t.Fatalf("change %+v", c)
	}
	path := "/security/changes/" + c.ID
	agent(other, "POST", path+"/claim", map[string]any{}, http.StatusNotFound, nil)
	agent(d, "POST", path+"/result", map[string]any{"state": "kept"}, http.StatusConflict, nil)
	var claimed struct{ Envelope security.Envelope }
	agent(d, "POST", path+"/claim", map[string]any{}, http.StatusOK, &claimed)
	if claimed.Envelope.Signature == "" {
		t.Fatal("the change is not signed")
	}
	agent(d, "POST", path+"/claim", map[string]any{}, http.StatusConflict, nil)
	b.decide(c, "keep", http.StatusConflict) // decided at the device
	var res struct {
		Verified bool
		Message  string
	}
	agent(d, "POST", path+"/result", map[string]any{"state": "applied"}, http.StatusOK, &res)
	if !res.Verified || !strings.Contains(res.Message, "SSH") {
		t.Fatalf("result %+v", res)
	}
	agent(d, "POST", path+"/result", map[string]any{"state": "kept"}, http.StatusOK, nil)
	b.waitFor(c.ID, model.ChangeKept)

	// A failed check tells the device to undo it.
	soon(t, "the scan is over", func() bool {
		b.srv.security.mu.Lock()
		defer b.srv.security.mu.Unlock()
		return !b.srv.security.scanning[d.deviceID]
	})
	c = b.change(d, nil, http.StatusAccepted)
	agent(d, "POST", "/security/changes/"+c.ID+"/claim", map[string]any{}, http.StatusOK, nil)
	b.ssh = func(int) error { return errors.New("signing in on port 22 failed") }
	agent(d, "POST", "/security/changes/"+c.ID+"/result", map[string]any{"state": "applied"}, http.StatusOK, &res)
	if res.Verified {
		t.Fatal("a failed login counts as verified")
	}
	agent(d, "POST", "/security/changes/"+c.ID+"/result", map[string]any{"state": "undone"}, http.StatusOK, nil)
	b.waitFor(c.ID, model.ChangeUndone)

	var man struct{ Signature string }
	agent(d, "GET", "/helper/manifest", nil, http.StatusOK, &man)
	agent(d, "GET", "/helper/files/linux-amd64/compute-hub-agent", nil, http.StatusNotFound, nil)
}

func TestSecurityIsForPeopleOnly(t *testing.T) {
	b := newSecurityBench(t)
	d := newFakeDevice(t, b.ts, b.client, "box", true, nil)
	b.scan(d)
	var tok struct{ Token string }
	decodeBody(t, postJSON(t, b.client, b.ts.URL+"/api/v1/api-tokens", map[string]any{"name": "all", "role": "operator", "scopes": []string{"read:devices", "write:actions", "write:wake"}, "expires_in_days": 1, "password": ownerPassword}), http.StatusCreated, &tok)
	_, viewer := addUser(t, b.ts, b.client, "viewer@example.com", model.RoleViewer)
	_, operator := addUser(t, b.ts, b.client, "operator@example.com", model.RoleOperator)
	dev := "/api/v1/devices/" + d.deviceID + "/security"
	for _, c := range []struct {
		method, path               string
		viewer, operator, apiToken int
	}{
		{"GET", "/api/v1/security", 200, 200, 401},
		{"GET", dev, 403, 200, 403},
		{"POST", dev + "/plan", 403, 403, 401},
		{"POST", dev + "/changes", 403, 403, 401},
		{"POST", dev + "/helper/off", 403, 403, 401},
		{"GET", "/api/v1/security/keys", 403, 200, 401},
		{"POST", "/api/v1/security/keys", 403, 403, 401},
		{"POST", "/api/v1/security/policies", 403, 403, 401},
		{"GET", "/api/v1/security/access", 403, 403, 401},
		{"POST", "/api/v1/security/access", 403, 403, 401},
		{"POST", "/api/v1/users", 403, 403, 401},
	} {
		for who, client := range map[*http.Client]int{viewer: c.viewer, operator: c.operator, http.DefaultClient: c.apiToken} {
			req, _ := http.NewRequest(c.method, b.ts.URL+c.path, strings.NewReader("{}"))
			if who == http.DefaultClient {
				req.Header.Set("Authorization", "Bearer "+tok.Token)
			}
			res, err := who.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			res.Body.Close()
			// A token is turned away in either way.
			if res.StatusCode != client && !(who == http.DefaultClient && (res.StatusCode == 401 || res.StatusCode == 403)) {
				t.Errorf("%s %s: %d, want %d", c.method, c.path, res.StatusCode, client)
			}
		}
	}
	if got := d.did(); len(got) != 0 {
		t.Fatalf("the device was asked to %v", got)
	}
}

func TestAccessRules(t *testing.T) {
	b := newSecurityBench(t)
	d := newFakeDevice(t, b.ts, b.client, "box", false, map[string]any{"file_roots": []map[string]string{{"id": "home", "label": "Home"}}, "terminal": true, "tunnels": true})
	e := newFakeDevice(t, b.ts, b.client, "other", false, nil)
	user, op := addUser(t, b.ts, b.client, "operator@example.com", model.RoleOperator)
	var tok struct{ Token string }
	decodeBody(t, postJSON(t, b.client, b.ts.URL+"/api/v1/api-tokens", map[string]any{"name": "mcp", "role": "operator", "scopes": []string{"write:actions"}, "expires_in_days": 1, "password": ownerPassword}), http.StatusCreated, &tok)
	rule := func(body map[string]any) string {
		t.Helper()
		var out struct{ Rule model.AccessRule }
		decodeBody(t, postJSON(t, b.client, b.ts.URL+"/api/v1/security/access", body), http.StatusCreated, &out)
		return out.Rule.ID
	}
	for _, bad := range []map[string]any{{"denied": []string{"ssh"}}, {"role": "operator", "user_id": user.ID, "denied": []string{"ssh"}}, {"role": "operator"}, {"role": "operator", "denied": []string{"root"}}, {"role": "king", "denied": []string{"ssh"}}} {
		decodeBody(t, postJSON(t, b.client, b.ts.URL+"/api/v1/security/access", bad), http.StatusBadRequest, nil)
	}
	code := func(c *http.Client, method, path string, body any) string {
		t.Helper()
		res := call(t, c, method, b.ts.URL+path, body)
		defer res.Body.Close()
		var out struct{ Error struct{ Code string } }
		_ = json.NewDecoder(res.Body).Decode(&out)
		return out.Error.Code
	}
	dev := "/api/v1/devices/" + d.deviceID
	workflow := map[string]any{"name": "w", "steps": []map[string]any{{"type": "wake_device", "device_id": d.deviceID}}}
	var saved struct{ Workflow model.Workflow }
	decodeBody(t, postJSON(t, op, b.ts.URL+"/api/v1/workflows", workflow), http.StatusCreated, &saved)

	id := rule(map[string]any{"user_id": user.ID, "device_id": d.deviceID, "denied": []string{"ssh", "power", "files", "services", "remote_desktop", "manage"}})
	for path, req := range map[string]struct {
		method string
		body   any
	}{
		dev + "/wake":           {"POST", nil},
		dev + "/files":          {"GET", nil},
		dev + "/files/download": {"GET", nil},
		dev + "/remote-desktop": {"GET", nil},
		dev + "/watches":        {"PUT", map[string]any{}},
		dev + "/labels":         {"PUT", map[string]any{}},
		dev + "/sessions":       {"POST", map[string]any{"kind": "ssh", "ssh_username": "sam"}},
		"/api/v1/workflows":     {"POST", workflow},
		"/api/v1/workflows/" + saved.Workflow.ID + "/run": {"POST", map[string]any{"confirm": true}},
	} {
		if got := code(op, req.method, path, req.body); got != "access_rule" {
			t.Errorf("%s %s: %q", req.method, path, got)
		}
	}
	if got := code(op, "POST", dev+"/actions", map[string]any{"action_type": "service_restart", "confirm": true, "params": map[string]string{"service": "docker", "target": "x"}}); got != "access_rule" && got != "forbidden" {
		t.Errorf("service action: %q", got)
	}
	// Other devices and people are not affected.
	if got := code(op, "POST", "/api/v1/devices/"+e.deviceID+"/wake", nil); got == "access_rule" {
		t.Error("the rule reaches another device")
	}
	if got := code(b.client, "GET", dev+"/remote-desktop", nil); got != "" {
		t.Errorf("the owner: %q", got)
	}
	// A scheduled run stands for the person who made the workflow.
	job, err := b.srv.workflows.EnqueueWorkflow(context.Background(), saved.Workflow, "schedule", nil, "scheduler")
	if err != nil {
		t.Fatal(err)
	}
	soon(t, "the scheduled run is refused", func() bool {
		j, _ := b.store.GetJob(context.Background(), job.ID)
		return j.Status == "failed" && strings.Contains(j.ErrorMessage, "access rule")
	})
	var mine struct {
		Denied   []string            `json:"denied"`
		DeniedOn map[string][]string `json:"denied_on"`
	}
	res, _ := op.Get(b.ts.URL + "/api/v1/security/permissions")
	decodeBody(t, res, 200, &mine)
	if len(mine.Denied) != 0 || !slices.Contains(mine.DeniedOn[d.deviceID], "files_write") {
		t.Fatalf("permissions %+v", mine)
	}
	decodeBody(t, call(t, b.client, "DELETE", b.ts.URL+"/api/v1/security/access/"+id, nil), http.StatusNoContent, nil)
	if got := code(op, "GET", dev+"/remote-desktop", nil); got != "" {
		t.Errorf("after the rule is gone: %q", got)
	}

	// A rule for administrators counts for a token with a lower role, too, and
	// can always be taken back.
	rule(map[string]any{"role": "admin", "denied": []string{"power", "terminal", "security"}})
	req, _ := http.NewRequest("POST", b.ts.URL+dev+"/actions", strings.NewReader(`{"action_type":"sleep","confirm":true}`))
	req.Header.Set("Authorization", "Bearer "+tok.Token)
	res, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusForbidden {
		t.Errorf("token: %d", res.StatusCode)
	}
	if got := code(b.client, "POST", dev+"/remote-access", map[string]any{"kind": "terminal", "password": ownerPassword}); got != "access_rule" {
		t.Errorf("terminal: %q", got)
	}
	if got := code(b.client, "GET", dev+"/security", nil); got != "" {
		t.Errorf("an administrator lost the security page: %q", got)
	}
}

// Whoever loses a right loses what they opened with it.
func TestWithdrawnAccessEndsConnections(t *testing.T) {
	b := newSecurityBench(t)
	user, op := addUser(t, b.ts, b.client, "operator@example.com", model.RoleOperator)
	open := func(perm string) context.Context {
		ctx, done := b.srv.track(httptest.NewRequest("GET", "/", nil), user, "dev", perm, model.RoleOperator)
		t.Cleanup(done)
		return ctx
	}
	ssh, files := open(model.PermSSH), open("")
	decodeBody(t, postJSON(t, b.client, b.ts.URL+"/api/v1/security/access", map[string]any{"role": "operator", "denied": []string{"ssh"}}), http.StatusCreated, nil)
	if ssh.Err() == nil || files.Err() != nil {
		t.Fatal("the wrong connection was closed")
	}
	decodeBody(t, call(t, b.client, "PATCH", b.ts.URL+"/api/v1/users/"+user.ID, map[string]any{"disabled": true}), http.StatusOK, nil)
	if files.Err() == nil {
		t.Fatal("a disabled user stays connected")
	}
	res, _ := op.Get(b.ts.URL + "/api/v1/devices")
	decodeBody(t, res, http.StatusUnauthorized, nil)
	decodeBody(t, postJSON(t, op, b.ts.URL+"/api/v1/auth/login", map[string]string{"email": user.Email, "password": "another-long-password-1"}), http.StatusUnauthorized, nil)
}

func TestUsers(t *testing.T) {
	b := newSecurityBench(t)
	users := b.ts.URL + "/api/v1/users"
	decodeBody(t, postJSON(t, b.client, users, map[string]any{"email": "x@example.com", "role": "viewer", "password": "another-long-password-1", "current_password": "no"}), http.StatusForbidden, nil)
	decodeBody(t, postJSON(t, b.client, users, map[string]any{"email": "x@example.com", "role": "viewer", "password": "short", "current_password": ownerPassword}), http.StatusBadRequest, nil)
	second, admin2 := addUser(t, b.ts, b.client, "second@example.com", model.RoleAdmin)
	owner, _, _ := b.store.GetUserByEmail(context.Background(), "owner@example.com")
	decodeBody(t, call(t, b.client, "PATCH", users+"/"+owner.ID, map[string]any{"role": "viewer"}), http.StatusConflict, nil)
	decodeBody(t, call(t, b.client, "PATCH", users+"/"+second.ID, map[string]any{"role": "viewer"}), http.StatusForbidden, nil) // needs the password
	decodeBody(t, call(t, admin2, "DELETE", users+"/"+owner.ID+"?confirm=true", nil), http.StatusNoContent, nil)
	if err := b.store.SetUserDisabled(context.Background(), second.ID, true); !errors.Is(err, store.ErrLastAdmin) {
		t.Fatalf("the last administrator: %v", err)
	}
	// Changing the password ends the other sessions and keeps this one.
	jar, _ := cookiejar.New(nil)
	elsewhere := &http.Client{Jar: jar}
	decodeBody(t, postJSON(t, elsewhere, b.ts.URL+"/api/v1/auth/login", map[string]string{"email": second.Email, "password": "another-long-password-1"}), 200, nil)
	decodeBody(t, postJSON(t, admin2, b.ts.URL+"/api/v1/auth/password", map[string]string{"current_password": "another-long-password-1", "password": "the-newest-password-2"}), http.StatusNoContent, nil)
	res, _ := admin2.Get(users)
	decodeBody(t, res, http.StatusOK, nil)
	res, _ = elsewhere.Get(users)
	decodeBody(t, res, http.StatusUnauthorized, nil)
}

func TestTooManyFailedLogins(t *testing.T) {
	b := newSecurityBench(t)
	for range loginLimit {
		decodeBody(t, postJSON(t, http.DefaultClient, b.ts.URL+"/api/v1/auth/login", map[string]string{"email": "owner@example.com", "password": "nope"}), http.StatusUnauthorized, nil)
	}
	decodeBody(t, postJSON(t, http.DefaultClient, b.ts.URL+"/api/v1/auth/login", map[string]string{"email": "owner@example.com", "password": ownerPassword}), http.StatusTooManyRequests, nil)
	res, _ := b.client.Get(b.ts.URL + "/api/v1/devices") // whoever is signed in stays so
	decodeBody(t, res, http.StatusOK, nil)
}

func (b *securityBench) key(id string) model.SSHKey {
	k, err := b.store.SSHKey(context.Background(), id)
	if err != nil {
		b.Fatal(err)
	}
	return k
}

func (b *securityBench) keyState(id, device, want string) {
	b.Helper()
	soon(b.T, "the key is "+want, func() bool {
		return slices.ContainsFunc(b.key(id).Devices, func(d model.SSHKeyDevice) bool { return d.DeviceID == device && d.State == want })
	})
}

func TestSSHKeyLife(t *testing.T) {
	b := newSecurityBench(t)
	d := newFakeDevice(t, b.ts, b.client, "box", false, nil)
	keys := b.ts.URL + "/api/v1/security/keys"
	add := func(body map[string]any, want int) model.SSHKey {
		t.Helper()
		req := map[string]any{"label": "Laptop", "public_key": keyA, "password": ownerPassword, "device_ids": []string{d.deviceID}}
		for k, v := range body {
			req[k] = v
		}
		var out struct{ Key model.SSHKey }
		decodeBody(t, postJSON(t, b.client, keys, req), want, &out)
		return out.Key
	}
	for name, bad := range map[string]map[string]any{
		"private":  {"public_key": "-----BEGIN OPENSSH PRIVATE KEY-----"},
		"options":  {"public_key": `command="sh" ` + keyA},
		"lines":    {"public_key": keyA + "\n" + keyB},
		"label":    {"label": "a\nb\" c"},
		"network":  {"from": []string{"10.0.0.1/8"}},
		"past":     {"expires_at": time.Now().Add(-time.Hour)},
		"old type": {"public_key": "ssh-dss AAAAB3NzaC1kc3M="},
	} {
		t.Log(name)
		add(bad, http.StatusBadRequest)
	}
	add(map[string]any{"password": "wrong"}, http.StatusForbidden)

	k := add(nil, http.StatusCreated)
	b.keyState(k.ID, d.deviceID, "active")
	d.mu.Lock()
	if len(d.grants) != 1 || !slices.Equal(d.grants[0].From, tailnet) {
		t.Errorf("a new key is not limited to the tailnet: %+v", d.grants)
	}
	d.mu.Unlock()
	add(nil, http.StatusConflict) // known already

	var rot struct{ Key model.SSHKey }
	decodeBody(t, postJSON(t, b.client, keys+"/"+k.ID+"/rotate", map[string]any{"public_key": keyB, "password": ownerPassword}), http.StatusCreated, &rot)
	b.keyState(rot.Key.ID, d.deviceID, "active")
	b.keyState(k.ID, d.deviceID, "removed")
	soon(t, "the old key is revoked", func() bool { return b.key(k.ID).RevokedAt != nil })
	decodeBody(t, call(t, b.client, "PATCH", keys+"/"+k.ID, map[string]any{"label": "x"}), http.StatusConflict, nil)

	// The last key of a device without password login needs a second thought.
	soon(t, "the scan is over", func() bool {
		b.srv.security.mu.Lock()
		defer b.srv.security.mu.Unlock()
		return !b.srv.security.scanning[d.deviceID]
	})
	d.mu.Lock()
	d.report.SSH.Config.PasswordAuth = false
	d.mu.Unlock()
	b.scan(d)
	revoke := keys + "/" + rot.Key.ID + "/revoke"
	decodeBody(t, postJSON(t, b.client, revoke, map[string]any{}), http.StatusBadRequest, nil)
	decodeBody(t, postJSON(t, b.client, revoke, map[string]any{"confirm": true}), http.StatusConflict, nil)
	decodeBody(t, call(t, b.client, "DELETE", keys+"/"+rot.Key.ID, nil), http.StatusConflict, nil)
	decodeBody(t, postJSON(t, b.client, revoke, map[string]any{"confirm": true, "accept_lockout": true}), http.StatusOK, nil)
	b.keyState(rot.Key.ID, d.deviceID, "removed")
	decodeBody(t, call(t, b.client, "DELETE", keys+"/"+rot.Key.ID, nil), http.StatusNoContent, nil)
}

func TestPlanKeys(t *testing.T) {
	now := time.Now()
	past, on := now.Add(-time.Minute), func(state string) []model.SSHKeyDevice {
		return []model.SSHKeyDevice{{DeviceID: "d", State: state}, {DeviceID: "other", State: "active"}}
	}
	for name, c := range map[string]struct {
		keys      []model.SSHKey
		stay, go_ []string
		involved  bool
	}{
		"nothing here":  {keys: []model.SSHKey{{ID: "a", Devices: []model.SSHKeyDevice{{DeviceID: "x", State: "active"}}}}},
		"new":           {keys: []model.SSHKey{{ID: "a", Devices: on("pending")}}, stay: []string{"a"}, involved: true},
		"expired":       {keys: []model.SSHKey{{ID: "a", ExpiresAt: &past, Devices: on("active")}}, go_: []string{"a"}, involved: true},
		"revoked":       {keys: []model.SSHKey{{ID: "a", RevokedAt: &past, Devices: on("active")}}, go_: []string{"a"}, involved: true},
		"gone":          {keys: []model.SSHKey{{ID: "a", Devices: on("removed")}}},
		"half rotated":  {keys: []model.SSHKey{{ID: "a", ReplacedBy: "b", Devices: on("active")}, {ID: "b", Devices: on("pending")}}, stay: []string{"a", "b"}, involved: true},
		"fully rotated": {keys: []model.SSHKey{{ID: "a", ReplacedBy: "b", Devices: on("active")}, {ID: "b", Devices: on("active")}}, stay: []string{"b"}, go_: []string{"a"}, involved: true},
	} {
		plan, involved := planKeys(c.keys, "d", now)
		if !slices.Equal(plan.active, c.stay) || !slices.Equal(plan.removing, c.go_) || involved != c.involved {
			t.Errorf("%s: %+v %v", name, plan, involved)
		}
	}
}

func TestSecurityNews(t *testing.T) {
	b := newSecurityBench(t)
	d := newFakeDevice(t, b.ts, b.client, "box", false, nil)
	d.report.Keys = []security.Key{{Fingerprint: "SHA256:old", Comment: "old"}}
	d.report.Accounts = []security.Account{{Name: "sam", Admin: true}}
	titles := func() []string {
		t.Helper()
		list, err := b.store.Notifications(context.Background(), 20)
		if err != nil {
			t.Fatal(err)
		}
		out := []string{}
		for _, n := range list {
			if n.Kind == model.NotifySecurity {
				out = append(out, n.Title)
			}
		}
		return out
	}
	b.scan(d)
	if got := titles(); len(got) != 0 {
		t.Fatalf("the first look is not news: %v", got)
	}
	off := false
	d.mu.Lock()
	d.report.Keys = append(d.report.Keys, security.Key{Fingerprint: "SHA256:new", Comment: "stranger"}, security.Key{Fingerprint: "SHA256:ours", Managed: true})
	d.report.Accounts = append(d.report.Accounts, security.Account{Name: "eve", Admin: true}, security.Account{Name: "guest"})
	d.report.Ports, d.report.PublicIP = []security.Port{{Port: 8080, Scope: "any"}, {Port: 50000, Scope: "any"}, {Port: 22, Scope: "tailnet"}}, true
	d.report.Firewall.Enabled = &off
	d.mu.Unlock()
	b.scan(d)
	b.scan(d) // once is enough
	got := titles()
	if len(got) != 3 || !slices.Contains(got, "New SSH key on box: stranger") || !slices.Contains(got, "New administrator on box: eve") || !slices.Contains(got, "Port 8080 of box is open to the internet") {
		t.Fatalf("news %v", got)
	}
	b.srv.checkAlerts(context.Background(), time.Now(), time.Now().Add(-time.Hour))
	if !slices.Contains(titles(), "The firewall of box is off") {
		t.Fatalf("news %v", titles())
	}
	on := true
	d.mu.Lock()
	d.report.Firewall.Enabled = &on
	d.mu.Unlock()
	b.scan(d)
	b.srv.checkAlerts(context.Background(), time.Now(), time.Now().Add(-time.Hour))
	if !slices.Contains(titles(), "The firewall of box is on again") {
		t.Fatalf("news %v", titles())
	}
}

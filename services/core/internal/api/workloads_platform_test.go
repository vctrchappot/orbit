package api

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/vctr/compute-hub/services/core/internal/model"
	"github.com/vctr/compute-hub/services/core/internal/store"
	"github.com/vctr/compute-hub/services/core/internal/workloads"
)

// hello says what the management agent of a bench can do.
func (b *workloadBench) hello(more map[string]any) {
	b.Helper()
	caps := map[string]any{"workloads": true, "workload_udp": true}
	for k, v := range more {
		caps[k] = v
	}
	b.device.send(b.T, "heartbeat", "", map[string]any{"hostname": "server", "os": "linux", "arch": "arm64", "capabilities": caps})
	want, _ := more["workload_reach"].(string)
	soon(b.T, "the abilities are known", func() bool {
		dev, _ := getDevice(b.T, b.client, b.ts, b.device.deviceID)
		return dev.Capabilities.WorkloadUDP && dev.Capabilities.WorkloadReach == want
	})
}

// second enrolls another device on the server of b.
func (b *workloadBench) second(name string) *workloadBench {
	o := &workloadBench{T: b.T, ts: b.ts, client: b.client, ports: echoPorts}
	o.device = enrollAndConnect(b.T, b.ts, b.client, name, map[string]any{"workloads": true})
	management := &fakeSide{testAgent: o.device, answer: func(_ string, params json.RawMessage) any { return o.ports(params) }}
	go management.listen()
	o.url = b.ts.URL + "/api/v1/devices/" + o.device.deviceID + "/workloads"
	return o
}

func (b *workloadBench) ready(side *fakeSide) {
	b.Helper()
	side.send(b.T, "workloads_state", "", capable())
	soon(b.T, "the features are known", func() bool { return len(b.list().Account.Features) > 0 })
}

// Whoever may not manage a device must not get around that with a route that
// somebody forgot.
func TestEveryWorkloadRouteHasAPermission(t *testing.T) {
	b := newWorkloadBench(t)
	free := map[string]bool{
		"GET /api/v1/devices/{id}/workloads":                  true, // what everybody sees
		"GET /api/v1/devices/{id}/workloads/{workload}/usage": true,
	}
	device := b.device.deviceID
	for _, method := range []string{"GET", "POST", "PUT", "DELETE"} {
		for _, path := range []string{"workloads", "workloads/image", "workloads/own", "workloads/setup", "workloads/revoke", "workloads/w", "workloads/w/state", "workloads/w/reach",
			"workloads/w/logs", "workloads/w/usage", "workloads/w/update", "workloads/w/backups", "workloads/w/backups/b", "workloads/w/backups/b/test", "workloads/w/backups/b/restore",
			"workloads/w/backups/b/copy", "workload-registries", "workload-registries/h", "kept-workloads/w"} {
			req, _ := http.NewRequest(method, "/api/v1/devices/"+device+"/"+path, nil)
			_, pattern := testServer.mux.Handler(req)
			if !strings.Contains(pattern, "/devices/{id}/") {
				continue
			}
			if pattern != "" && routePermissions[pattern] == "" && !free[pattern] {
				t.Errorf("%s needs no permission", pattern)
			}
		}
	}
}

func TestReach(t *testing.T) {
	b := newWorkloadBench(t)
	var mu sync.Mutex
	var asked []workloads.Access
	broken, garbled := false, false
	b.ports = func(params json.RawMessage) any {
		var p struct{ Ports []workloads.Access }
		_ = json.Unmarshal(params, &p)
		mu.Lock()
		defer mu.Unlock()
		asked = p.Ports
		if garbled {
			return "nonsense"
		}
		out := []workloads.PortResult{}
		for _, a := range p.Ports {
			r := workloads.PortResult{Port: a.Port, Protocol: a.Protocol, Reach: a.Reach}
			if broken && a.Reach != "" {
				r.Outside = "the port is in use"
			}
			out = append(out, r)
		}
		return workloads.OpenPorts{Host: "server.example.ts.net", Ports: out, Home: []string{"192.168.1.5"}}
	}
	side := b.enroll()
	b.ready(side)
	b.hello(nil)
	app := gameApp()
	app["access"] = append(app["access"].([]map[string]any), map[string]any{"name": "Map", "container": "server", "container_port": 27015, "port": 8443, "web": true},
		map[string]any{"name": "Other", "container": "server", "container_port": 27015, "port": 9000, "web": true})
	// What a request says about the reach does not count when installing.
	made := b.install(app)
	url := b.url + "/" + made.ID + "/reach"
	open := func(port int, protocol, reach string) map[string]any {
		return map[string]any{"port": port, "protocol": protocol, "reach": reach, "password": adminPassword, "confirm": true}
	}
	put := func(client *http.Client, body map[string]any, want int) (v workloadView) {
		t.Helper()
		var out struct{ Workload workloadView }
		decodeBody(t, sendAs(t, client, "PUT", url, "", body), want, &out)
		return out.Workload
	}
	put(b.client, open(27015, "udp", "home"), http.StatusConflict) // the owner said nothing
	b.hello(map[string]any{"workload_reach": "home"})
	put(b.client, open(27015, "udp", "public"), http.StatusConflict)
	_, operator := addUser(t, b.ts, b.client, "operator@example.com", model.RoleOperator)
	put(operator, open(27015, "udp", "home"), http.StatusForbidden)
	wrong := open(27015, "udp", "home")
	wrong["password"] = "wrong"
	put(b.client, wrong, http.StatusForbidden)
	unsure := open(27015, "udp", "home")
	delete(unsure, "confirm")
	put(b.client, unsure, http.StatusBadRequest)
	put(b.client, open(1, "udp", "home"), http.StatusNotFound)
	put(b.client, open(27015, "udp", "world"), http.StatusBadRequest)

	revision := side.told()[0].Revision
	v := put(b.client, open(27015, "udp", "home"), http.StatusOK)
	if a := v.Access; a[0].Reach != "tailnet" || a[0].OpenOutside || a[1].Reach != "home" || !a[1].OpenOutside || len(a[1].HomeAddresses) != 1 {
		t.Fatalf("%+v", a)
	}
	mu.Lock()
	if asked[0].Reach != "" || asked[1].Reach != "home" {
		t.Fatalf("%+v", asked)
	}
	mu.Unlock()

	b.hello(map[string]any{"workload_reach": "public"})
	put(b.client, open(9000, "", "public"), http.StatusConflict) // not a port of Funnel
	if a := put(b.client, open(8443, "", "public"), http.StatusOK).Access[2]; !a.OpenOutside || len(a.HomeAddresses) != 0 {
		t.Fatalf("%+v", a)
	}
	mu.Lock()
	broken = true
	mu.Unlock()
	if a := put(b.client, open(27015, "tcp", "public"), http.StatusOK).Access[0]; a.OpenOutside || !a.Open || a.OutsideMessage != "the port is in use" {
		t.Fatalf("claims to be open: %+v", a)
	}
	// Closing needs no password.
	if a := put(b.client, map[string]any{"port": 27015, "protocol": "tcp", "reach": "tailnet"}, http.StatusOK).Access[0]; a.Reach != "tailnet" || a.OutsideMessage != "" {
		t.Fatalf("%+v", a)
	}
	if got := side.told()[0].Revision; got != revision {
		t.Fatal("the containers would notice", got)
	}

	// Other settings leave it as it is; a way in that leads elsewhere starts private.
	app["name"] = "Renamed"
	app["access"].([]map[string]any)[2]["container_port"] = 27016
	app["containers"].([]map[string]any)[0]["ports"] = []map[string]any{{"container": 27015}, {"container": 27016}, {"container": 27015, "protocol": "udp"}}
	var changed struct{ Workload workloadView }
	decodeBody(t, sendAs(t, b.client, "PUT", b.url+"/"+made.ID, "", app), http.StatusAccepted, &changed)
	if a := changed.Workload.Access; a[1].Reach != "home" || a[2].Reach != "tailnet" {
		t.Fatalf("%+v", a)
	}
	// A device that does not answer keeps its ports: say so instead of "closed".
	mu.Lock()
	broken = false
	mu.Unlock()
	closing := map[string]any{"port": 27015, "protocol": "udp", "reach": "tailnet"}
	if a := put(b.client, open(27015, "udp", "home"), http.StatusOK).Access[1]; !a.OpenOutside {
		t.Fatalf("%+v", a)
	}
	mu.Lock()
	garbled = true
	mu.Unlock()
	if a := put(b.client, closing, http.StatusOK).Access[1]; a.Reach != "tailnet" || a.OutsideMessage == "" {
		t.Fatalf("claims to be closed: %+v", a)
	}
	mu.Lock()
	garbled = false
	mu.Unlock()
	if a := put(b.client, closing, http.StatusOK).Access[1]; a.OutsideMessage != "" {
		t.Fatalf("%+v", a)
	}
	put(b.client, open(27015, "udp", "home"), http.StatusOK)
	b.device.conn.CloseNow()
	soon(t, "the device is gone", func() bool { return !testServer.hub.IsAgentConnected(b.device.deviceID) })
	if a := put(b.client, closing, http.StatusOK).Access[1]; a.Reach != "tailnet" || a.OutsideMessage == "" {
		t.Fatalf("%+v", a)
	}
}

func TestReachDoesNotComeBack(t *testing.T) {
	b := newWorkloadBench(t)
	b.ports = echoPorts
	side := b.enroll()
	b.ready(side)
	b.hello(map[string]any{"workload_reach": "public"})
	id := b.install(gameApp()).ID
	decodeBody(t, sendAs(t, b.client, "PUT", b.url+"/"+id+"/reach", "", map[string]any{"port": 27015, "protocol": "udp", "reach": "public", "password": adminPassword, "confirm": true}), http.StatusOK, nil)
	decodeBody(t, sendAs(t, b.client, "DELETE", b.url+"/"+id, "", map[string]any{"confirm": true}), http.StatusAccepted, nil)
	decodeBody(t, sendAs(t, b.client, "PUT", b.url+"/"+id+"/reach", "", map[string]any{"port": 27015, "protocol": "udp", "reach": "tailnet"}), http.StatusConflict, nil)
	soon(t, "the agent is told", func() bool { l := side.told(); return len(l) > 0 && l[0].Wanted == "removed" })
	side.send(t, "workloads_state", "", capable(map[string]any{"id": id, "revision": side.told()[0].Revision, "state": "removed"}))
	soon(t, "it is gone", func() bool { return len(b.list().Workloads) == 0 })
	var back struct{ Workload workloadView }
	decodeBody(t, sendAs(t, b.client, "POST", b.ts.URL+"/api/v1/devices/"+b.device.deviceID+"/kept-workloads/"+id, "", map[string]any{"password": adminPassword}), http.StatusAccepted, &back)
	for _, a := range back.Workload.Access {
		if a.Reach != "tailnet" {
			t.Fatalf("%+v", a)
		}
	}
}

func TestLifecycleNeedsANewAgent(t *testing.T) {
	b := newWorkloadBench(t)
	b.ports = echoPorts
	side := b.enroll()
	old := capable()
	old["features"] = []string{"udp", "updates", "registries"}
	side.send(t, "workloads_state", "", old)
	soon(t, "the features are known", func() bool { return len(b.list().Account.Features) > 0 })
	b.hello(nil)
	app := gameApp()
	c := app["containers"].([]map[string]any)[0]
	c["restart"] = "always" // the same as nothing
	b.install(app)
	c["restart"], c["stop_signal"] = "on-failure", "SIGINT"
	decodeBody(t, sendAs(t, b.client, "POST", b.url+"/own", "", app), http.StatusConflict, nil)
	b.ready(side)
	soon(t, "all features are known", func() bool { return len(b.list().Account.Features) == len(workloads.Features) })
	if v := b.install(app); v.Containers[0].Restart != "on-failure" {
		t.Fatalf("%+v", v.Containers)
	}
	soon(t, "the agent gets both", func() bool { return len(side.told()) == 2 })
	if l := side.told(); l[0].Managed() || l[1].Containers[0].StopSignal != "SIGINT" {
		t.Fatalf("%+v", l)
	}
	c["restart"] = "sometimes"
	decodeBody(t, sendAs(t, b.client, "POST", b.url+"/own", "", app), http.StatusBadRequest, nil)
}

func TestLiveLogs(t *testing.T) {
	b := newWorkloadBench(t)
	b.ports = echoPorts
	side := b.enroll()
	side.answer = func(_ string, params json.RawMessage) any {
		var p struct{ After string }
		_ = json.Unmarshal(params, &p)
		return map[string]any{"lines": []string{"after " + p.After}, "cursor": "s=2;i=3"}
	}
	b.ready(side)
	b.hello(nil)
	url := b.url + "/" + b.install(gameApp()).ID + "/logs"
	var out struct {
		Lines  []string
		Cursor string
	}
	decodeBody(t, sendAs(t, b.client, "GET", url+"?after=s%3D1%3Bi%3D2", "", nil), http.StatusOK, &out)
	if out.Cursor != "s=2;i=3" || out.Lines[0] != "after s=1;i=2" {
		t.Fatalf("%+v", out)
	}
	decodeBody(t, sendAs(t, b.client, "GET", url+"?after="+strings.Repeat("x", 2000), "", nil), http.StatusBadRequest, nil)
}

func TestOwnTemplates(t *testing.T) {
	b := newWorkloadBench(t)
	url := b.ts.URL + "/api/v1/workload-templates/own"
	body := gameApp()
	delete(body, "password")
	body["description"] = "For friends"
	body["containers"].([]map[string]any)[0]["secrets"] = []map[string]string{{"env": "RCON", "name": "rcon"}}
	var made struct{ Template store.OwnTemplate }
	decodeBody(t, sendAs(t, b.client, "POST", url, "", body), http.StatusOK, &made)
	tpl := made.Template
	if tpl.ID == "" || tpl.CreatedBy == "" || len(tpl.Access) != 2 || tpl.Containers[0].MemoryMB != 512 || tpl.Containers[0].Ports[0].Host != 0 {
		t.Fatalf("%+v", tpl)
	}
	_, operator := addUser(t, b.ts, b.client, "operator@example.com", model.RoleOperator)
	decodeBody(t, sendAs(t, operator, "GET", url, "", nil), http.StatusForbidden, nil)
	decodeBody(t, sendAs(t, operator, "POST", url, "", body), http.StatusForbidden, nil)
	body["name"] = "Better"
	decodeBody(t, sendAs(t, b.client, "PUT", url+"/"+tpl.ID, "", body), http.StatusOK, nil)
	decodeBody(t, sendAs(t, b.client, "PUT", url+"/nothing", "", body), http.StatusNotFound, nil)
	body["containers"].([]map[string]any)[0]["volumes"] = []map[string]string{{"name": "x", "path": "/proc"}}
	decodeBody(t, sendAs(t, b.client, "POST", url, "", body), http.StatusBadRequest, nil)
	var list struct{ Templates []store.OwnTemplate }
	decodeBody(t, sendAs(t, b.client, "GET", url, "", nil), http.StatusOK, &list)
	if len(list.Templates) != 1 || list.Templates[0].Name != "Better" || list.Templates[0].Containers[0].Secrets[0].Name != "rcon" {
		t.Fatalf("%+v", list)
	}
	decodeBody(t, sendAs(t, b.client, "DELETE", url+"/"+tpl.ID, "", nil), http.StatusBadRequest, nil)
	decodeBody(t, sendAs(t, b.client, "DELETE", url+"/"+tpl.ID, "", map[string]any{"confirm": true}), http.StatusNoContent, nil)
	decodeBody(t, sendAs(t, b.client, "DELETE", url+"/"+tpl.ID, "", map[string]any{"confirm": true}), http.StatusNotFound, nil)
}

func TestGoBackToAVersion(t *testing.T) {
	b := newWorkloadBench(t)
	b.ports = echoPorts
	side := b.enroll()
	var mu sync.Mutex
	digest := byte('2')
	side.answer = func(string, json.RawMessage) any {
		mu.Lock()
		defer mu.Unlock()
		return workloads.ImageInfo{Image: "docker.io/example/game@sha256:" + strings.Repeat(string(digest), 64)}
	}
	b.ready(side)
	b.hello(map[string]any{"workload_reach": "home"})
	id := b.install(gameApp()).ID
	update := func(more map[string]any, want int) {
		t.Helper()
		body := map[string]any{"password": adminPassword, "confirm": true}
		for k, v := range more {
			body[k] = v
		}
		decodeBody(t, sendAs(t, b.client, "POST", b.url+"/"+id+"/update", "", body), want, nil)
	}
	end := func(ok bool) workloadView {
		t.Helper()
		soon(t, "the agent is told", func() bool { l := side.told(); return len(l) == 1 && l[0].Update != nil })
		w := side.told()[0]
		side.send(t, "workloads_state", "", capable(map[string]any{"id": id, "revision": w.Revision, "state": "running",
			"update": map[string]any{"revision": w.Update.Revision, "ok": ok, "at": time.Now().UTC()}}))
		soon(t, "the update is over", func() bool { return !b.list().Workloads[0].Updating })
		return b.list().Workloads[0]
	}
	update(map[string]any{"back": 1}, http.StatusNotFound)
	update(nil, http.StatusAccepted)
	v := end(true)
	if len(v.Previous) != 1 || v.Previous[0].Images["server"].Image != "docker.io/example/game"+oldDigest || v.Previous[0].Images["server"].Tag != "1" {
		t.Fatalf("%+v", v.Previous)
	}
	mu.Lock()
	digest = '3'
	mu.Unlock()
	update(nil, http.StatusAccepted)
	decodeBody(t, sendAs(t, b.client, "PUT", b.url+"/"+id+"/reach", "", map[string]any{"port": 27015, "protocol": "udp", "reach": "home", "password": adminPassword, "confirm": true}), http.StatusOK, nil)
	if v = end(false); v.Access[1].Reach != "home" {
		t.Fatal("the update undid what somebody opened meanwhile")
	}
	if len(v.Previous) != 1 { // what never ran well is no version to go back to
		t.Fatalf("%+v", v.Previous)
	}
	update(map[string]any{"back": v.Previous[0].ID, "versions": map[string]string{"server": "2"}}, http.StatusBadRequest)
	update(map[string]any{"back": v.Previous[0].ID}, http.StatusAccepted)
	v = end(true)
	if v.Containers[0].Image != "docker.io/example/game"+oldDigest || len(v.Previous) != 1 || v.Previous[0].Images["server"].Image != "docker.io/example/game"+newDigest {
		t.Fatalf("%+v %+v", v.Containers, v.Previous)
	}
}

func TestRemember(t *testing.T) {
	version := func(n int) []workloads.Container {
		return []workloads.Container{{Name: "a", Image: "docker.io/x/y@sha256:" + strings.Repeat(string(rune('a'+n)), 64)}}
	}
	row := store.WorkloadRow{}
	for n := range 8 {
		before := row.Containers
		row.Revision, row.Containers = int64(n+1), version(n)
		if before != nil {
			row.Remember(before, time.Now())
		}
	}
	if len(row.Previous) != 5 || row.Previous[0].Images["a"].Image != version(6)[0].Image {
		t.Fatalf("%+v", row.Previous)
	}
	now := row.Containers
	row.Remember(now, time.Now())
	if len(row.Previous) != 5 {
		t.Fatal("no change counts as a version")
	}
}

func TestPlacement(t *testing.T) {
	small := newWorkloadBench(t)
	small.ports = echoPorts
	big := small.second("big")
	small.second("off")
	sides := map[*workloadBench]*fakeSide{small: small.enroll(), big: big.enroll()}
	var mu sync.Mutex
	arm := false
	for b, side := range sides {
		side.answer = func(string, json.RawMessage) any {
			mu.Lock()
			defer mu.Unlock()
			if b == big && arm {
				return map[string]any{"error": "there is no version of it for this device (arm64)"}
			}
			return workloads.ImageInfo{Image: "docker.io/example/game" + oldDigest}
		}
		b.hello(nil)
	}
	rep := capable()
	small.ready(sides[small])
	rep["memory_mb"], rep["arch"], rep["disk_free_mb"] = 16384, "arm64", 100_000
	sides[big].send(t, "workloads_state", "", rep)
	soon(t, "the big one is known", func() bool { return big.list().Account.MemoryMB == 16384 })
	ask := func(client *http.Client, body map[string]any, want int) map[string]placementView {
		t.Helper()
		var out struct{ Placements []placementView }
		decodeBody(t, sendAs(t, client, "POST", small.ts.URL+"/api/v1/workload-placements", "", body), want, &out)
		by := map[string]placementView{}
		for _, p := range out.Placements {
			by[p.DeviceName] = p
		}
		return by
	}
	want := func(mb int) map[string]any {
		return map[string]any{"containers": []map[string]any{{"name": "a", "image": "example/game:1", "memory_mb": mb}}}
	}
	got := ask(small.client, want(1024), http.StatusOK)
	if len(got) != 3 || !got["big"].Recommended || !got["big"].Fits || got["big"].Arch != "arm64" || got["big"].MemoryFreeMB != 16384 || !got["server"].Fits || got["server"].Recommended ||
		got["off"].Fits || got["off"].Reason == "" {
		t.Fatalf("%+v", got)
	}
	if got = ask(small.client, want(8000), http.StatusOK); got["server"].Fits || !strings.Contains(got["server"].Reason, "GB") {
		t.Fatalf("%+v", got)
	}
	mu.Lock()
	arm = true
	mu.Unlock()
	if got = ask(small.client, want(1024), http.StatusOK); got["big"].Fits || !strings.Contains(got["big"].Reason, "arm64") || !got["server"].Recommended {
		t.Fatalf("%+v", got)
	}
	if got = ask(small.client, map[string]any{"template": "minecraft", "memory_mb": 6000}, http.StatusOK); got["server"].Fits {
		t.Fatalf("%+v", got)
	}
	ask(small.client, map[string]any{}, http.StatusBadRequest)
	_, operator := addUser(t, small.ts, small.client, "operator@example.com", model.RoleOperator)
	ask(operator, want(1024), http.StatusForbidden)
}

// copyBench is two devices whose agents do what the real ones do with a copy.
type copyBench struct {
	from, to *workloadBench
	id       string
	mu       sync.Mutex
	dropped  bool
	got      []byte
	problem  string
	stop     bool
	// tell reports the result of a copy as the device that gets it.
	tell func(transfer, id string) (*http.Response, error)
}

const copiedBackup = "20270301-040000"

func newCopyBench(t *testing.T) *copyBench {
	c := &copyBench{from: newWorkloadBench(t)}
	c.from.ports = echoPorts
	c.to = c.from.second("target")
	a, b := c.from.enroll(), c.to.enroll()
	data := strings.Repeat("world", 1000)
	base := c.from.ts.URL + "/api/v1/agent/workloads/copies/"
	call := func(method, url, token string, body io.Reader) (*http.Response, error) {
		req, _ := http.NewRequest(method, url, body)
		req.Header.Set("Authorization", "Bearer "+token)
		return http.DefaultClient.Do(req)
	}
	c.tell = func(transfer, id string) (*http.Response, error) {
		return call("POST", base+transfer+"/result", b.token, strings.NewReader(`{"id":"`+id+`","error":""}`))
	}
	a.answer = func(kind string, params json.RawMessage) any {
		var p struct {
			ID, Backup, Transfer string
			Key                  []byte
		}
		_ = json.Unmarshal(params, &p)
		switch kind {
		case "workload_backups":
			return map[string]any{"backups": []map[string]any{{"id": copiedBackup, "kind": "manual", "bytes": len(data)}}}
		case "copy_send":
			if string(p.Key) != "a public key" || p.Backup != copiedBackup || p.ID != c.id {
				t.Errorf("%+v", p)
			}
			go func() {
				c.mu.Lock()
				stop := c.stop
				c.mu.Unlock()
				if stop {
					_, _ = call("PUT", base+p.Transfer, a.token, io.MultiReader(strings.NewReader("wor"), errReader{}))
					_, _ = call("POST", base+p.Transfer+"/result", a.token, strings.NewReader(`{"error":"The disk broke"}`))
					return
				}
				// The other side of the connection is not for this device.
				if res, err := call("GET", base+p.Transfer, a.token, nil); err != nil || res.StatusCode != http.StatusNotFound {
					t.Error("the source read its own copy:", res, err)
				}
				if res, err := call("POST", base+p.Transfer+"/result", a.token, strings.NewReader(`{"error":""}`)); err != nil || res.StatusCode != http.StatusBadRequest {
					t.Error("the source says that it worked:", res, err)
				}
				res, err := call("PUT", base+p.Transfer, a.token, strings.NewReader(data))
				if err != nil || res.StatusCode != http.StatusNoContent {
					t.Error(res, err)
				}
			}()
		}
		return map[string]any{}
	}
	b.answer = func(kind string, params json.RawMessage) any {
		var p struct{ ID, Transfer string }
		_ = json.Unmarshal(params, &p)
		switch kind {
		case "image_info":
			return workloads.ImageInfo{Image: "docker.io/example/game" + oldDigest}
		case "copy_expect":
			return map[string]any{"key": []byte("a public key")}
		case "copy_take":
			go func() {
				res, err := call("GET", base+p.Transfer, b.token, nil)
				if err != nil || res.StatusCode != http.StatusOK {
					t.Error(res, err)
					return
				}
				got, err := io.ReadAll(res.Body)
				problem := ""
				c.mu.Lock()
				c.got = got
				if problem = c.problem; err != nil {
					problem = "The connection ended"
				}
				c.mu.Unlock()
				raw, _ := json.Marshal(map[string]string{"error": problem})
				_, _ = call("POST", base+p.Transfer+"/result", b.token, bytes.NewReader(raw))
			}()
		case "copy_drop":
			c.mu.Lock()
			c.dropped = true
			c.mu.Unlock()
		}
		return map[string]any{}
	}
	c.from.ready(a)
	c.to.ready(b)
	c.from.hello(map[string]any{"workload_reach": "public"})
	c.to.hello(nil)
	c.id = c.from.install(gameApp()).ID
	return c
}

type errReader struct{}

func (errReader) Read([]byte) (int, error) { return 0, errors.New("the disk broke") }

func (c *copyBench) start(client *http.Client, more map[string]any, want int) {
	c.from.Helper()
	body := map[string]any{"device_id": c.to.device.deviceID, "password": adminPassword}
	for k, v := range more {
		body[k] = v
	}
	decodeBody(c.from.T, sendAs(c.from.T, client, "POST", c.from.url+"/"+c.id+"/backups/"+copiedBackup+"/copy", "", body), want, nil)
}

func (c *copyBench) end() copyView {
	c.from.Helper()
	soon(c.from.T, "the copy ends", func() bool { v := c.from.list().Workloads[0].Copy; return v != nil && v.Done })
	return *c.from.list().Workloads[0].Copy
}

func TestCopyBetweenDevices(t *testing.T) {
	c := newCopyBench(t)
	admin := c.from.client
	decodeBody(t, sendAs(t, admin, "PUT", c.from.url+"/"+c.id+"/reach", "", map[string]any{"port": 27015, "protocol": "udp", "reach": "public", "password": adminPassword, "confirm": true}), http.StatusOK, nil)
	c.to.install(gameApp()) // has the same ports already
	_, operator := addUser(t, c.from.ts, admin, "operator@example.com", model.RoleOperator)
	c.start(operator, nil, http.StatusForbidden)
	c.start(admin, map[string]any{"password": "wrong"}, http.StatusForbidden)
	c.start(admin, map[string]any{"device_id": c.from.device.deviceID}, http.StatusBadRequest)
	c.start(admin, map[string]any{"device_id": "nobody"}, http.StatusNotFound)

	c.start(admin, map[string]any{"name": "Second world"}, http.StatusAccepted)
	v := c.end()
	if v.Error != "" || v.WorkloadID == "" || v.Bytes != 5000 || v.DeviceName != "target" {
		t.Fatalf("%+v", v)
	}
	c.mu.Lock()
	if len(c.got) != 5000 {
		t.Fatal(len(c.got), "bytes arrived")
	}
	c.mu.Unlock()
	// The answer got lost: the device asks again and must not delete the data.
	for id, want := range map[string]int{v.WorkloadID: http.StatusNoContent, "wl_somethingelse": http.StatusNotFound} {
		if res, err := c.tell("cp_forgotten0000000", id); err != nil || res.StatusCode != want {
			t.Fatal(id, res, err)
		}
	}
	list := c.to.list().Workloads
	if len(list) != 2 || list[1].ID != v.WorkloadID || list[1].Name != "Second world" || list[1].Wanted != "running" || list[1].Access[1].Port != 27016 || list[1].Access[1].Reach != "tailnet" {
		t.Fatalf("%+v", list)
	}
	if w := c.from.list().Workloads; len(w) != 1 || w[0].Wanted != "running" || w[0].Access[1].Reach != "public" {
		t.Fatalf("the original changed: %+v", w)
	}
}

func TestCopyThatFails(t *testing.T) {
	c := newCopyBench(t)
	c.problem = "The data did not arrive completely"
	c.start(c.from.client, nil, http.StatusAccepted)
	if v := c.end(); !strings.Contains(v.Error, "completely") || v.WorkloadID != "" {
		t.Fatalf("%+v", v)
	}
	c.mu.Lock()
	c.problem, c.stop = "", true
	c.mu.Unlock()
	c.start(c.from.client, nil, http.StatusAccepted)
	if v := c.end(); v.Error == "" {
		t.Fatalf("%+v", v)
	}
	if len(c.to.list().Workloads) != 0 {
		t.Fatal("something was installed")
	}
}

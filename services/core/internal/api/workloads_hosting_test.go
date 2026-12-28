package api

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/vctr/compute-hub/services/core/internal/model"
	"github.com/vctr/compute-hub/services/core/internal/workloads"
)

const adminPassword = "a-very-strong-password-123"

var (
	oldDigest = "@sha256:" + strings.Repeat("1", 64)
	newDigest = "@sha256:" + strings.Repeat("2", 64)
)

// newest version of the agent, with the permission for any image.
func capable(states ...map[string]any) map[string]any {
	rep := report(4096, states...)
	rep["own_images"], rep["features"] = true, workloads.Features
	return rep
}

func gameApp() map[string]any {
	return map[string]any{
		"password": adminPassword, "name": "Game",
		"containers": []map[string]any{{"name": "server", "image": "docker.io/example/game" + oldDigest, "tag": "1", "user": 1000,
			"volumes": []map[string]string{{"name": "data", "path": "/data"}},
			"ports":   []map[string]any{{"container": 27015}, {"container": 27015, "protocol": "udp"}}}},
		"access": []map[string]any{
			{"name": "Console", "container": "server", "container_port": 27015, "port": 27015},
			{"name": "Game", "container": "server", "container_port": 27015, "port": 27015, "protocol": "udp"}},
	}
}

// echoPorts opens everything that it is asked to.
func echoPorts(params json.RawMessage) any {
	var p struct{ Ports []workloads.Access }
	_ = json.Unmarshal(params, &p)
	out := []workloads.PortResult{}
	for _, a := range p.Ports {
		out = append(out, workloads.PortResult{Port: a.Port, Protocol: a.Protocol})
	}
	return map[string]any{"host": "server.example.ts.net", "ports": out}
}

func (b *workloadBench) allowUDP() {
	b.Helper()
	b.device.send(b.T, "heartbeat", "", map[string]any{"hostname": "server", "os": "linux", "capabilities": map[string]any{"workloads": true, "workload_udp": true}})
	soon(b.T, "the device says that it can pass on UDP", func() bool {
		dev, _ := getDevice(b.T, b.client, b.ts, b.device.deviceID)
		return dev.Capabilities.WorkloadUDP
	})
}

func (b *workloadBench) install(body map[string]any) workloadView {
	b.Helper()
	var made struct{ Workload workloadView }
	decodeBody(b.T, sendAs(b.T, b.client, "POST", b.url+"/own", "", body), http.StatusAccepted, &made)
	return made.Workload
}

func TestUDPNeedsBothAgents(t *testing.T) {
	b := newWorkloadBench(t)
	asked := make(chan []workloads.Access, 50)
	b.ports = func(params json.RawMessage) any {
		var p struct{ Ports []workloads.Access }
		_ = json.Unmarshal(params, &p)
		asked <- p.Ports
		return echoPorts(params)
	}
	side := b.enroll()
	refused := func(why string) {
		t.Helper()
		res := sendAs(t, b.client, "POST", b.url+"/own", "", gameApp())
		body, _ := io.ReadAll(res.Body)
		res.Body.Close()
		if res.StatusCode != http.StatusConflict || !strings.Contains(string(body), "too old") {
			t.Fatalf("%s: %d %s", why, res.StatusCode, body)
		}
	}
	old := capable()
	delete(old, "features")
	side.send(t, "workloads_state", "", old)
	soon(t, "the account is ready", func() bool { return b.list().Account.OwnImages })
	refused("an old workload agent")
	side.send(t, "workloads_state", "", capable())
	soon(t, "the features are known", func() bool { return len(b.list().Account.Features) > 0 })
	refused("an old management agent")
	b.allowUDP()

	made := b.install(gameApp())
	soon(t, "both ways in are open", func() bool {
		a := b.list().Workloads[0].Access
		return len(a) == 2 && a[0].Open && a[1].Open && a[0].Port == 27015 && a[1].Port == 27015 && a[0].Protocol == "tcp" && a[1].Protocol == "udp"
	})
	if w := side.told()[0]; w.Validate() != nil || !w.HasUDP() || w.ID != made.ID {
		t.Fatalf("%+v", w)
	}

	// Going back to an old management agent must not open the port as TCP.
	b.device.send(t, "heartbeat", "", map[string]any{"hostname": "server", "os": "linux", "capabilities": map[string]any{"workloads": true}})
	soon(t, "the device lost the ability", func() bool {
		dev, _ := getDevice(t, b.client, b.ts, b.device.deviceID)
		return !dev.Capabilities.WorkloadUDP
	})
	for len(asked) > 0 {
		<-asked
	}
	decodeBody(t, sendAs(t, b.client, "PUT", b.url+"/"+made.ID+"/state", "", map[string]any{"wanted": "running"}), http.StatusAccepted, nil)
	for _, a := range <-asked {
		if a.Protocol == "udp" || a.Name == "Game" {
			t.Fatalf("asked an old agent to open %+v", a)
		}
	}
	soon(t, "the page says why", func() bool {
		a := b.list().Workloads[0].Access
		return a[0].Open && !a[1].Open && strings.Contains(a[1].Message, "too old")
	})
}

func TestUpdateAndRollback(t *testing.T) {
	b := newWorkloadBench(t)
	b.ports = echoPorts
	side := b.enroll()
	var mu sync.Mutex
	digest, lookups := oldDigest, []string{}
	side.answer = func(kind string, params json.RawMessage) any {
		var p struct{ Image string }
		_ = json.Unmarshal(params, &p)
		mu.Lock()
		defer mu.Unlock()
		if kind != "image_info" {
			return map[string]any{"error": "unknown request"}
		}
		lookups = append(lookups, p.Image)
		if strings.HasSuffix(p.Image, ":other") {
			return workloads.ImageInfo{Image: "docker.io/evil/game" + newDigest}
		}
		return workloads.ImageInfo{Image: "docker.io/example/game" + digest, DownloadMB: 7}
	}
	side.send(t, "workloads_state", "", capable())
	soon(t, "the features are known", func() bool { return len(b.list().Account.Features) > 0 })
	b.allowUDP()
	id := b.install(gameApp()).ID
	one := b.url + "/" + id + "/update"
	ask := func(client *http.Client, body map[string]any, want int) {
		t.Helper()
		decodeBody(t, sendAs(t, client, "POST", one, "", body), want, nil)
	}
	yes := func(more map[string]string) map[string]any {
		return map[string]any{"password": adminPassword, "confirm": true, "versions": more}
	}

	var found struct{ Containers []updateView }
	decodeBody(t, sendAs(t, b.client, "GET", one, "", nil), http.StatusOK, &found)
	if len(found.Containers) != 1 || found.Containers[0].Available || lookups[0] != "docker.io/example/game:1" {
		t.Fatalf("%+v %v", found, lookups)
	}
	ask(b.client, yes(nil), http.StatusConflict) // nothing newer
	mu.Lock()
	digest = newDigest
	mu.Unlock()
	decodeBody(t, sendAs(t, b.client, "GET", one, "", nil), http.StatusOK, &found)
	if !found.Containers[0].Available || found.Containers[0].DownloadMB != 7 {
		t.Fatalf("%+v", found)
	}
	_, operator := addUser(t, b.ts, b.client, "operator@example.com", model.RoleOperator)
	ask(operator, yes(nil), http.StatusForbidden)
	ask(b.client, map[string]any{"password": "wrong", "confirm": true}, http.StatusForbidden)
	ask(b.client, map[string]any{"password": adminPassword}, http.StatusBadRequest)
	ask(b.client, yes(map[string]string{"nobody": "2"}), http.StatusBadRequest)
	ask(b.client, yes(map[string]string{"server": "other"}), http.StatusBadRequest) // another image

	ask(b.client, yes(map[string]string{"server": "2"}), http.StatusAccepted)
	soon(t, "the agent is told", func() bool { l := side.told(); return len(l) == 1 && l[0].Update != nil })
	w := side.told()[0]
	if err := w.Validate(); err != nil || w.Containers[0].Image != "docker.io/example/game"+newDigest || w.Containers[0].Tag != "2" ||
		w.Update.Previous["server"] != (workloads.Version{Image: "docker.io/example/game" + oldDigest, Tag: "1"}) || w.Edited != 0 {
		t.Fatalf("%v %+v", err, w)
	}
	if v := b.list().Workloads[0]; !v.Updating || v.Containers[0].Tag != "1" {
		t.Fatalf("shows a version that has not worked yet: %+v", v)
	}
	ask(b.client, yes(nil), http.StatusConflict) // one at a time
	decodeBody(t, sendAs(t, b.client, "PUT", b.url+"/"+id, "", gameApp()), http.StatusConflict, nil)

	end := func(revision int64, ok bool) {
		side.send(t, "workloads_state", "", capable(map[string]any{"id": id, "revision": revision, "state": "running",
			"update": map[string]any{"revision": revision, "ok": ok, "message": "it did not start", "at": time.Now().UTC()}}))
	}
	end(w.Revision, false)
	soon(t, "the old version is wanted again", func() bool {
		l := side.told()
		return l[0].Update == nil && l[0].Containers[0].Image == "docker.io/example/game"+oldDigest && l[0].Containers[0].Tag == "1" && l[0].Revision == w.Revision+1
	})
	if v := b.list().Workloads[0]; v.Updating || v.LastUpdate == nil || v.LastUpdate.OK || v.LastUpdate.Message != "it did not start" {
		t.Fatalf("%+v", v)
	}

	ask(b.client, yes(nil), http.StatusAccepted)
	soon(t, "the agent is told again", func() bool { return side.told()[0].Update != nil })
	w = side.told()[0]
	end(w.Update.Revision-1, true) // an old report
	end(w.Update.Revision, true)
	soon(t, "the new version stays", func() bool {
		l := side.told()
		return l[0].Update == nil && l[0].Containers[0].Image == "docker.io/example/game"+newDigest
	})
	if v := b.list().Workloads[0]; !v.LastUpdate.OK || v.Updating {
		t.Fatalf("%+v", v)
	}
	decodeBody(t, sendAs(t, b.client, "PUT", b.url+"/"+id+"/state", "", map[string]any{"wanted": "stopped", "confirm": true}), http.StatusAccepted, nil)
	ask(b.client, yes(map[string]string{"server": "3"}), http.StatusConflict) // it could not prove itself
}

func TestRemovedDataCanComeBack(t *testing.T) {
	b := newWorkloadBench(t)
	b.ports = echoPorts
	side := b.enroll()
	side.send(t, "workloads_state", "", capable())
	soon(t, "the features are known", func() bool { return len(b.list().Account.Features) > 0 })
	b.allowUDP()
	id := b.install(gameApp()).ID
	kept := b.ts.URL + "/api/v1/devices/" + b.device.deviceID + "/kept-workloads/" + id
	remove := func(data bool) int64 {
		t.Helper()
		decodeBody(t, sendAs(t, b.client, "DELETE", b.url+"/"+id, "", map[string]any{"confirm": true, "delete_data": data}), http.StatusAccepted, nil)
		soon(t, "the agent is told", func() bool { l := side.told(); return len(l) > 0 && l[0].Wanted == "removed" })
		return side.told()[0].Revision
	}
	list := func() (out struct {
		Workloads []workloadView
		Kept      []keptView
	}) {
		decodeBody(t, sendAs(t, b.client, "GET", b.url, "", nil), http.StatusOK, &out)
		return out
	}
	gone := func(revision int64) {
		side.send(t, "workloads_state", "", capable(map[string]any{"id": id, "revision": revision, "state": "removed"}))
		soon(t, "it is gone", func() bool { return len(list().Workloads) == 0 })
	}
	gone(remove(false))
	if got := list().Kept; len(got) != 1 || got[0].ID != id || got[0].KeptAt.IsZero() {
		t.Fatalf("%+v", got)
	}
	decodeBody(t, sendAs(t, b.client, "GET", b.url+"/"+id, "", nil), http.StatusNotFound, nil)

	other := b.install(gameApp()) // takes the ports meanwhile
	if other.Access[0].Port != 27015 {
		t.Fatalf("%+v", other)
	}
	decodeBody(t, sendAs(t, b.client, "POST", kept, "", map[string]any{"password": "wrong"}), http.StatusForbidden, nil)
	var back struct{ Workload workloadView }
	decodeBody(t, sendAs(t, b.client, "POST", kept, "", map[string]any{"password": adminPassword}), http.StatusAccepted, &back)
	if back.Workload.ID != id || back.Workload.Access[0].Port != 27016 || back.Workload.Access[1].Port != 27016 {
		t.Fatalf("%+v", back.Workload)
	}
	soon(t, "the agent runs both", func() bool {
		l := side.told()
		return len(l) == 2 && l[0].ID == id && l[0].Wanted == "running" && l[0].Validate() == nil
	})
	decodeBody(t, sendAs(t, b.client, "POST", kept, "", map[string]any{"password": adminPassword}), http.StatusNotFound, nil)

	gone2 := remove(false)
	side.send(t, "workloads_state", "", capable(map[string]any{"id": id, "revision": gone2, "state": "removed"}))
	soon(t, "its data is kept again", func() bool { return len(list().Kept) == 1 })
	// The device repeats itself, for example when it connects again.
	side.send(t, "workloads_state", "", capable(map[string]any{"id": id, "revision": gone2, "state": "removed"}, map[string]any{"id": other.ID, "revision": 1, "state": "running", "message": "second report"}))
	soon(t, "the second report arrived", func() bool { return list().Workloads[0].Message == "second report" })
	if len(list().Kept) != 1 {
		t.Fatal("a repeated report deleted the only trace of the data")
	}
	decodeBody(t, sendAs(t, b.client, "DELETE", kept, "", nil), http.StatusBadRequest, nil)
	decodeBody(t, sendAs(t, b.client, "DELETE", kept, "", map[string]any{"confirm": true}), http.StatusAccepted, nil)
	soon(t, "the agent is told to delete the data", func() bool { l := side.told(); return len(l) == 2 && l[0].Wanted == "removed" && l[0].DeleteData })
	side.send(t, "workloads_state", "", capable(map[string]any{"id": id, "revision": side.told()[0].Revision, "state": "removed"}))
	soon(t, "nothing is left", func() bool { l := list(); return len(l.Kept) == 0 && len(l.Workloads) == 1 })
}

func TestRegistryLogins(t *testing.T) {
	b := newWorkloadBench(t)
	side := b.enroll()
	const secret = "registry-secret-456"
	var mu sync.Mutex
	got := map[string]string{}
	side.answer = func(kind string, params json.RawMessage) any {
		mu.Lock()
		defer mu.Unlock()
		p := map[string]string{}
		_ = json.Unmarshal(params, &p)
		if p["password"] == "expired" {
			return map[string]any{"error": "the registry does not accept this user name and password"}
		}
		got = p
		got["kind"] = kind
		return map[string]any{}
	}
	url := b.ts.URL + "/api/v1/devices/" + b.device.deviceID + "/workload-registries"
	login := func(password, host, pass string) map[string]any {
		return map[string]any{"password": password, "host": host, "username": "ann", "secret": pass}
	}
	old := capable()
	delete(old, "features")
	side.send(t, "workloads_state", "", old)
	soon(t, "the account is ready", func() bool { return b.list().Account.OwnImages })
	decodeBody(t, sendAs(t, b.client, "POST", url, "", login(adminPassword, "ghcr.io", secret)), http.StatusConflict, nil)
	side.send(t, "workloads_state", "", capable())
	soon(t, "the features are known", func() bool { return len(b.list().Account.Features) > 0 })

	_, operator := addUser(t, b.ts, b.client, "operator@example.com", model.RoleOperator)
	decodeBody(t, sendAs(t, operator, "POST", url, "", login(adminPassword, "ghcr.io", secret)), http.StatusForbidden, nil)
	decodeBody(t, sendAs(t, operator, "GET", url, "", nil), http.StatusForbidden, nil)
	decodeBody(t, sendAs(t, b.client, "POST", url, "", login("wrong", "ghcr.io", secret)), http.StatusForbidden, nil)
	for _, host := range []string{"localhost", "127.0.0.1:5000", "", "a b.io"} {
		decodeBody(t, sendAs(t, b.client, "POST", url, "", login(adminPassword, host, secret)), http.StatusBadRequest, nil)
	}
	decodeBody(t, sendAs(t, b.client, "POST", url, "", login(adminPassword, "ghcr.io", "expired")), http.StatusBadRequest, nil)
	decodeBody(t, sendAs(t, b.client, "POST", url, "", login(adminPassword, "https://GHCR.io/", secret)), http.StatusNoContent, nil)
	mu.Lock()
	if got["host"] != "ghcr.io" || got["password"] != secret || got["kind"] != "registry_save" {
		t.Fatal(got)
	}
	mu.Unlock()
	rep := capable()
	rep["registries"] = []workloads.Registry{{Host: "ghcr.io", Username: "ann"}}
	side.send(t, "workloads_state", "", rep)
	var list struct{ Registries []workloads.Registry }
	soon(t, "the login is listed", func() bool {
		decodeBody(t, sendAs(t, b.client, "GET", url, "", nil), http.StatusOK, &list)
		return len(list.Registries) == 1 && list.Registries[0].Username == "ann"
	})
	audit := sendAs(t, b.client, "GET", b.ts.URL+"/api/v1/audit-logs", "", nil)
	var log bytes.Buffer
	_, _ = log.ReadFrom(audit.Body)
	audit.Body.Close()
	if !strings.Contains(log.String(), "workloads.registry_saved") || strings.Contains(log.String(), secret) {
		t.Fatal("the audit log lacks the login or has its password")
	}
	decodeBody(t, sendAs(t, b.client, "DELETE", url+"/ghcr.io", "", nil), http.StatusBadRequest, nil)
	decodeBody(t, sendAs(t, b.client, "DELETE", url+"/ghcr.io", "", map[string]any{"confirm": true}), http.StatusNoContent, nil)
}

func TestWorkloadUsageHistory(t *testing.T) {
	b := newWorkloadBench(t)
	b.ports = echoPorts
	side := b.enroll()
	side.send(t, "workloads_state", "", capable())
	soon(t, "the features are known", func() bool { return len(b.list().Account.Features) > 0 })
	b.allowUDP()
	id := b.install(gameApp()).ID
	for _, cpu := range []float64{50, 150} {
		side.send(t, "workloads_state", "", capable(
			map[string]any{"id": id, "revision": 1, "state": "running", "data_bytes": 4096, "usage": []map[string]any{
				{"container": "server", "cpu_percent": cpu, "memory_bytes": 1000, "pids": 3, "network_rate": 30}}},
			map[string]any{"id": "wl_somebodyelse", "revision": 1, "state": "running", "usage": []map[string]any{{"container": "x", "cpu_percent": 1}}}))
	}
	soon(t, "the usage is shown", func() bool {
		w := b.list().Workloads[0]
		return len(w.Usage) == 1 && *w.Usage[0].CPUPercent == 150 && *w.DataBytes == 4096
	})
	var out struct {
		Points []struct {
			CPUMax    float64 `json:"cpu_max"`
			MemoryAvg float64 `json:"memory_avg"`
			Network   float64 `json:"network_avg"`
		}
	}
	decodeBody(t, sendAs(t, b.client, "GET", b.url+"/"+id+"/usage?range=6h", "", nil), http.StatusOK, &out)
	last := out.Points[len(out.Points)-1]
	if last.CPUMax != 150 || last.MemoryAvg != 1000 || last.Network != 30 {
		t.Fatalf("%+v", out)
	}
	decodeBody(t, sendAs(t, b.client, "GET", b.url+"/"+id+"/usage?range=1y", "", nil), http.StatusBadRequest, nil)
	if err := testServer.store.PruneWorkloadLoads(context.Background(), time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	decodeBody(t, sendAs(t, b.client, "GET", b.url+"/"+id+"/usage", "", nil), http.StatusOK, &out)
	if len(out.Points) != 0 {
		t.Fatalf("%+v", out)
	}
}

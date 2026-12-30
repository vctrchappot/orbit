package api

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/vctr/compute-hub/services/core/internal/model"
	"github.com/vctr/compute-hub/services/core/internal/workloads"
)

// serviceBench is a server with a device that is ready, and a service account.
// Every request is held against the contract.
type serviceBench struct {
	*workloadBench
	*contractChecker
	side    *fakeSide
	account string
	token   string

	mu      sync.Mutex
	asked   []string // what the device was asked
	refuse  string   // its next answer is this error
	backups []map[string]any
}

var allQuota = model.ServiceQuota{Workloads: 5, MemoryMB: 4096, CPUs: 8, PIDs: 4096, Ports: 20, DataMB: 1000, Backups: 2}

func accountBody(devices ...string) map[string]any {
	return map[string]any{"name": "Panel", "scopes": model.ServiceScopes, "networks": []string{"127.0.0.1"}, "devices": append([]string{}, devices...), "quota": allQuota, "password": adminPassword}
}

func newServiceBench(t *testing.T) *serviceBench {
	b := &serviceBench{workloadBench: newWorkloadBench(t), contractChecker: newContractChecker(t)}
	b.ports = echoPorts
	b.side = b.enroll()
	b.side.answer = b.deviceAnswers
	b.ready(b.side)
	b.allowUDP()
	b.admin("PUT", "/service-accounts/enabled", map[string]any{"enabled": true, "password": adminPassword}, http.StatusNoContent, nil)
	b.account = b.newAccount(accountBody(b.device.deviceID))
	b.token = b.newToken(b.account)
	return b
}

// deviceAnswers answers like a workload agent.
func (b *serviceBench) deviceAnswers(kind string, params json.RawMessage) any {
	var p struct {
		ID, Action, Backup, Image, Host string
		Secrets                         map[string]string
	}
	_ = json.Unmarshal(params, &p)
	b.mu.Lock()
	defer b.mu.Unlock()
	b.asked = append(b.asked, strings.TrimSpace(kind+" "+p.Action+p.Host))
	if b.refuse != "" {
		msg := b.refuse
		b.refuse = ""
		return map[string]any{"error": msg}
	}
	switch kind {
	case "image_info":
		return workloads.ImageInfo{Image: p.Image, DownloadMB: 7}
	case "workload_logs":
		return map[string]any{"lines": []string{"Done!"}, "cursor": "c1"}
	case "workload_backups":
		return map[string]any{"backups": b.backups}
	case "workload_backup":
		if p.Action == "create" {
			b.backups = append(b.backups, map[string]any{"id": fmt.Sprintf("20270301-04000%d", len(b.backups)), "kind": "manual", "bytes": 5, "created_at": "2027-03-01T04:00:00Z"})
		}
	}
	return map[string]any{}
}

func (b *serviceBench) wasAsked(what string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return slices.Contains(b.asked, what)
}

func (b *serviceBench) admin(method, path string, body any, want int, out any) {
	b.Helper()
	decodeBody(b.T, sendAs(b.T, b.client, method, b.ts.URL+"/api/v1"+path, "", body), want, out)
}

func (b *serviceBench) newAccount(body map[string]any) string {
	b.Helper()
	var out struct{ Account model.ServiceAccount }
	b.admin("POST", "/service-accounts", body, http.StatusCreated, &out)
	return out.Account.ID
}

func (b *serviceBench) newToken(account string) string {
	b.Helper()
	var out struct{ Token string }
	b.admin("POST", "/service-accounts/"+account+"/credentials", map[string]any{"label": "test", "expires_in_days": 30, "password": adminPassword}, http.StatusCreated, &out)
	if !strings.HasPrefix(out.Token, "chv_") {
		b.Fatal(out.Token)
	}
	return out.Token
}

// with sends a request of a service and returns its status and body.
func (b *serviceBench) with(token, method, path string, body any, header http.Header) (int, []byte) {
	b.Helper()
	raw := []byte{}
	if body != nil {
		raw, _ = json.Marshal(body)
	}
	req, _ := http.NewRequest(method, b.ts.URL+serviceBase+path, bytes.NewReader(raw))
	for k, v := range header {
		req.Header[k] = v
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		b.Fatal(err)
	}
	defer res.Body.Close()
	answer, _ := io.ReadAll(res.Body)
	b.check(b.T, method, path, raw, res, answer)
	return res.StatusCode, answer
}

// ok is a request that has to work.
func (b *serviceBench) ok(method, path string, body, out any) int {
	b.Helper()
	status, raw := b.with(b.token, method, path, body, nil)
	if status >= 300 {
		b.Fatalf("%s %s: %d %s", method, path, status, raw)
	}
	if out != nil {
		if err := json.Unmarshal(raw, out); err != nil {
			b.Fatal(err)
		}
	}
	return status
}

func errorCode(raw []byte) string {
	var e struct{ Error struct{ Code string } }
	_ = json.Unmarshal(raw, &e)
	return e.Error.Code
}

// no is a request that has to be refused with this code.
func (b *serviceBench) no(code, method, path string, body any) {
	b.Helper()
	b.refused(b.token, code, method, path, body, nil)
}

func (b *serviceBench) refused(token, code, method, path string, body any, header http.Header) {
	b.Helper()
	if status, raw := b.with(token, method, path, body, header); errorCode(raw) != code {
		b.Fatalf("%s %s: %d %s, want %s", method, path, status, raw, code)
	}
}

func gameSpec(version, digest string) map[string]any {
	return map[string]any{"name": "Game", "version": version,
		"containers": []map[string]any{{"name": "server", "image": "registry.example.com/team/game" + digest, "tag": version, "user": 1000,
			"env": map[string]string{"MODE": "live"}, "secrets": []map[string]string{{"env": "ADMIN_PASSWORD", "name": "admin"}},
			"resources": map[string]any{"memory_mb": 512, "cpus": 1, "pids": 256},
			"volumes":   []map[string]string{{"name": "data", "path": "/data"}},
			"ports":     []map[string]any{{"port": 27015}, {"port": 27015, "protocol": "udp"}}}},
		"endpoints": []map[string]any{
			{"name": "Console", "container": "server", "container_port": 27015, "port": 27015},
			{"name": "Game", "container": "server", "container_port": 27015, "port": 27015, "protocol": "udp"}},
		"parameters": []map[string]any{
			{"key": "title", "container": "server", "env": "TITLE", "type": "string", "pattern": "[A-Za-z ]{1,20}", "default": "A game"},
			{"key": "players", "container": "server", "env": "PLAYERS", "type": "integer", "min": 1, "max": 64, "required": true}},
	}
}

func (b *serviceBench) propose(spec map[string]any) string {
	b.Helper()
	var out struct{ Blueprint blueprintView }
	b.ok("POST", "/blueprints", spec, &out)
	return out.Blueprint.ID
}

func (b *serviceBench) decide(blueprint, decision string, want int) {
	b.Helper()
	b.admin("POST", "/service-blueprints/"+blueprint+"/decision", map[string]any{"decision": decision, "password": adminPassword}, want, nil)
}

func (b *serviceBench) approved(spec map[string]any) string {
	b.Helper()
	id := b.propose(spec)
	b.decide(id, "approved", http.StatusNoContent)
	return id
}

func deployment(reference, blueprint string, more map[string]any) map[string]any {
	d := map[string]any{"reference": reference, "name": "Game of " + reference, "blueprint_id": blueprint, "parameters": map[string]string{"players": "8"}, "secrets": map[string]string{"admin": secretValue}}
	for k, v := range more {
		d[k] = v
	}
	return d
}

const secretValue = "very-secret-value-789"

func (b *serviceBench) deploy(reference, blueprint string) serviceWorkload {
	b.Helper()
	var out struct{ Workload serviceWorkload }
	if status := b.ok("POST", "/workloads", deployment(reference, blueprint, nil), &out); status != http.StatusAccepted {
		b.Fatal(status)
	}
	return out.Workload
}

func (b *serviceBench) get(id string) serviceWorkload {
	b.Helper()
	var out struct{ Workload serviceWorkload }
	b.ok("GET", "/workloads/"+id, nil, &out)
	return out.Workload
}

// onDevice is what the device was told about a workload, once it has that revision.
func (b *serviceBench) onDevice(id string, revision int64) (w workloads.Workload) {
	b.Helper()
	soon(b.T, "the device is told", func() bool {
		for _, o := range b.side.told() {
			if o.ID == id && o.Revision >= revision {
				w = o
				return true
			}
		}
		return false
	})
	return w
}

// report says what runs, and waits until the service sees that.
func (b *serviceBench) report(id, state string, more map[string]any) {
	b.Helper()
	entry := map[string]any{"id": id, "revision": b.get(id).Revision, "state": state}
	for k, v := range more {
		entry[k] = v
	}
	b.side.send(b.T, "workloads_state", "", capable(entry))
	if state != "removed" {
		soon(b.T, "the service sees "+state, func() bool { return b.get(id).State == state })
	}
}

func (b *serviceBench) events() (types []string) {
	b.Helper()
	var out struct {
		Events []struct{ Type string }
		Cursor string
	}
	for {
		b.ok("GET", "/events?limit=3&after="+out.Cursor, nil, &out)
		if len(out.Events) == 0 {
			return types
		}
		for _, e := range out.Events {
			types = append(types, e.Type)
		}
	}
}

var yes = map[string]any{"confirm": true}

// The whole life of a workload, with every endpoint of the contract.
func TestServiceLifecycle(t *testing.T) {
	b := newServiceBench(t)
	node := b.device.deviceID

	var me struct {
		APIVersion string `json:"api_version"`
		Quota      model.ServiceQuota
		Usage      quotaUse
	}
	b.ok("GET", "/service", nil, &me)
	if me.APIVersion != ServiceAPIVersion || me.Quota != allQuota || me.Usage != (quotaUse{}) {
		t.Fatalf("%+v", me)
	}
	var nodes struct{ Nodes []serviceNodeView }
	b.ok("GET", "/nodes", nil, &nodes)
	if len(nodes.Nodes) != 1 || nodes.Nodes[0].ID != node || nodes.Nodes[0].Status != "ready" || !slices.Contains(nodes.Nodes[0].Features, "udp") {
		t.Fatalf("%+v", nodes)
	}
	b.ok("GET", "/nodes/"+node, nil, nil)

	// Nothing runs before somebody approved it.
	first := b.propose(gameSpec("1", oldDigest))
	if again := b.propose(gameSpec("1", oldDigest)); again != first {
		t.Fatal("proposing again made another blueprint")
	}
	b.no("already_exists", "POST", "/blueprints", gameSpec("1", newDigest))
	b.no("blueprint_not_approved", "POST", "/workloads", deployment("one", first, nil))
	b.no("blueprint_not_approved", "POST", "/placements", map[string]any{"blueprint_id": first})
	b.no("blueprint_not_approved", "PUT", "/nodes/"+node+"/registries/registry.example.com", map[string]any{"username": "u", "password": "p"})
	b.decide(first, "approved", http.StatusNoContent)
	b.ok("GET", "/blueprints/"+first, nil, nil)
	b.ok("GET", "/blueprints?status=approved", nil, nil)

	// The private registry.
	registry := "/nodes/" + node + "/registries/registry.example.com"
	b.refuse = "the registry does not accept this user name and password"
	b.no("refused_by_node", "PUT", registry, map[string]any{"username": "u", "password": "wrong"})
	b.ok("PUT", registry, map[string]any{"username": "robot", "password": "registry-password-1"}, nil)
	var logins struct{ Registries []workloads.Registry }
	b.ok("GET", "/nodes/"+node+"/registries", nil, &logins)
	if len(logins.Registries) != 1 || logins.Registries[0].Username != "robot" || !b.wasAsked("registry_save registry.example.com") {
		t.Fatalf("%+v", logins)
	}
	b.no("blueprint_not_approved", "PUT", "/nodes/"+node+"/registries/other.example.com", map[string]any{"username": "u", "password": "p"})

	var places struct {
		Placements []struct {
			NodeID            string `json:"node_id"`
			Fits, Recommended bool
		}
	}
	b.ok("POST", "/placements", map[string]any{"blueprint_id": first}, &places)
	if len(places.Placements) != 1 || !places.Placements[0].Fits || !places.Placements[0].Recommended {
		t.Fatalf("%+v", places)
	}

	// Deploying, and doing it again.
	one := b.deploy("customer-1", first)
	if one.NodeID != node || one.State != "pending" || *one.BlueprintID != first || *one.Backup.Hour != defaultBackupHour {
		t.Fatalf("%+v", one)
	}
	var same struct{ Workload serviceWorkload }
	if status := b.ok("POST", "/workloads", deployment("customer-1", first, nil), &same); status != http.StatusOK || same.Workload.ID != one.ID {
		t.Fatal(status, same)
	}
	w := b.onDevice(one.ID, 1)
	if err := w.Validate(); err != nil || w.Containers[0].Env["TITLE"] != "A game" || w.Containers[0].Env["PLAYERS"] != "8" || w.Containers[0].Env["MODE"] != "live" || !w.HasUDP() {
		t.Fatalf("%v %+v", err, w)
	}
	b.report(one.ID, "running", map[string]any{"data_bytes": 5 << 20, "started_at": time.Now().UTC(),
		"usage": []map[string]any{{"container": "server", "cpu_percent": 12.5, "memory_bytes": 1 << 20, "pids": 3, "network_rate": 10.0}}})
	soon(t, "both ways in are open", func() bool {
		e := b.get(one.ID).Endpoints
		return len(e) == 2 && e[0].Open && e[1].Open && e[1].Protocol == "udp" && e[1].Port == 27015 && e[1].Address == "server.example.ts.net" && e[1].Reach == "tailnet"
	})
	if v := b.get(one.ID); *v.DataBytes != 5<<20 || len(v.Usage) != 1 {
		t.Fatalf("%+v", v)
	}
	var list struct{ Workloads []serviceWorkload }
	if b.ok("GET", "/workloads?reference=customer-1&node_id="+node, nil, &list); len(list.Workloads) != 1 {
		t.Fatalf("%+v", list)
	}
	if b.ok("GET", "/workloads?reference=nobody", nil, &list); len(list.Workloads) != 0 {
		t.Fatalf("%+v", list)
	}

	path := "/workloads/" + one.ID
	b.ok("GET", path+"/metrics?range=6h", nil, nil)
	b.no("invalid_request", "GET", path+"/metrics?range=9y", nil)
	b.ok("GET", path+"/logs", nil, nil)
	b.no("not_found", "GET", path+"/logs?container=other", nil)

	// Lifecycle.
	b.no("confirmation_required", "POST", path+"/stop", map[string]any{})
	b.ok("POST", path+"/stop", yes, nil)
	b.onDevice(one.ID, 2)
	b.report(one.ID, "stopped", nil)
	b.no("not_running", "POST", path+"/restart", yes)
	b.ok("POST", path+"/start", nil, nil)
	b.report(one.ID, "running", nil)
	b.ok("POST", path+"/restart", yes, nil)
	if w := b.onDevice(one.ID, 4); w.Edited != 4 {
		t.Fatalf("the containers do not start again: %+v", w)
	}
	b.ok("PUT", path+"/secrets", map[string]any{"secrets": map[string]string{"admin": "another"}, "confirm": true}, nil)
	b.no("invalid_request", "PUT", path+"/secrets", map[string]any{"secrets": map[string]string{"unknown": "x"}, "confirm": true})
	b.no("invalid_request", "PUT", path+"/secrets", map[string]any{"secrets": map[string]string{}, "confirm": true})
	change := map[string]any{"blueprint_id": first, "name": "New name", "parameters": map[string]string{"players": "16"}, "resources": map[string]any{"server": map[string]any{"memory_mb": 1024}}, "confirm": true}
	var changed struct{ Workload serviceWorkload }
	b.ok("PUT", path, change, &changed)
	if v := changed.Workload; v.Name != "New name" || v.Containers[0].Resources.MemoryMB != 1024 {
		t.Fatalf("%+v", v)
	}
	if w := b.onDevice(one.ID, changed.Workload.Revision); w.Containers[0].Env["PLAYERS"] != "16" {
		t.Fatalf("%+v", w)
	}
	b.report(one.ID, "running", nil)

	// Backups.
	b.ok("PUT", path+"/backup-schedule", map[string]any{"hour": 5}, nil)
	b.ok("PUT", path+"/backup-schedule", map[string]any{"hour": nil}, &changed)
	if changed.Workload.Backup.Hour != nil {
		t.Fatal("still planned")
	}
	for _, bad := range []any{24, "5", -1} {
		b.no("invalid_request", "PUT", path+"/backup-schedule", map[string]any{"hour": bad})
	}
	b.no("invalid_request", "PUT", path+"/backup-schedule", map[string]any{})
	b.no("confirmation_required", "POST", path+"/backups", map[string]any{})
	b.ok("POST", path+"/backups", yes, nil)
	b.ok("POST", path+"/backups", yes, nil)
	b.no("quota_exceeded", "POST", path+"/backups", yes)
	var kept struct{ Backups []struct{ ID string } }
	b.ok("GET", path+"/backups", nil, &kept)
	if len(kept.Backups) != 2 {
		t.Fatalf("%+v", kept)
	}
	backup := path + "/backups/" + kept.Backups[0].ID
	b.ok("POST", backup+"/test", nil, nil)
	b.no("confirmation_required", "POST", backup+"/restore", map[string]any{})
	b.ok("POST", backup+"/restore", yes, nil)
	b.no("confirmation_required", "DELETE", backup, nil)
	b.ok("DELETE", backup+"?confirm=true", nil, nil)
	b.no("not_found", "POST", path+"/backups/nonsense/test", nil)

	// An update that fails and one that works, then back.
	second := b.approved(gameSpec("2", newDigest))
	other := gameSpec("2-more-memory", newDigest)
	other["containers"].([]map[string]any)[0]["resources"] = map[string]any{"memory_mb": 768, "cpus": 1, "pids": 256}
	b.no("not_an_update", "POST", path+"/update", map[string]any{"blueprint_id": b.approved(other), "confirm": true})
	b.no("no_change", "POST", path+"/update", map[string]any{"blueprint_id": first, "confirm": true})
	var v struct{ Workload serviceWorkload }
	finish := func(worked bool) serviceWorkload {
		t.Helper()
		rev := v.Workload.Revision
		if !v.Workload.Update.InProgress {
			t.Fatalf("%+v", v)
		}
		b.no("busy", "POST", path+"/restart", yes)
		b.no("busy", "PUT", path, change)
		if w := b.onDevice(one.ID, rev); w.Update == nil {
			t.Fatalf("%+v", w)
		}
		b.side.send(t, "workloads_state", "", capable(map[string]any{"id": one.ID, "revision": rev, "state": "running",
			"update": map[string]any{"revision": rev, "ok": worked, "message": "tried", "at": time.Now().UTC()}}))
		soon(t, "the update ended", func() bool {
			u := b.get(one.ID).Update
			return !u.InProgress && u.Last != nil && u.Last.Succeeded == worked
		})
		return b.get(one.ID)
	}
	next := map[string]any{"blueprint_id": second, "confirm": true}
	b.ok("POST", path+"/update", next, &v)
	if now := finish(false); *now.BlueprintID != first || !strings.HasSuffix(now.Containers[0].Image, oldDigest) {
		t.Fatalf("a failed update has to leave the old blueprint: %+v", now)
	}
	b.report(one.ID, "running", nil)
	b.ok("POST", path+"/update", next, &v)
	now := finish(true)
	if *now.BlueprintID != second || !strings.HasSuffix(now.Containers[0].Image, newDigest) || len(now.Previous) == 0 {
		t.Fatalf("%+v", now)
	}
	b.report(one.ID, "running", nil)
	i := slices.IndexFunc(now.Previous, func(p serviceVersionView) bool { return strings.HasSuffix(p.Images["server"], oldDigest) })
	if i < 0 {
		t.Fatalf("%+v", now.Previous)
	}
	back := map[string]any{"version_id": now.Previous[i].ID, "confirm": true}
	b.no("not_found", "POST", path+"/rollback", map[string]any{"version_id": 999999, "confirm": true})
	b.decide(first, "revoked", http.StatusNoContent)
	b.no("blueprint_not_approved", "POST", path+"/rollback", back)
	b.decide(first, "approved", http.StatusNoContent)
	b.ok("POST", path+"/rollback", back, &v)
	if now := finish(true); *now.BlueprintID != first || !strings.HasSuffix(now.Containers[0].Image, oldDigest) {
		t.Fatalf("%+v", now)
	}
	b.report(one.ID, "running", nil)

	// Removing keeps the data, which can come back or go for good.
	remove := func(query string) {
		t.Helper()
		b.no("confirmation_required", "DELETE", path, nil)
		b.ok("DELETE", path+query, nil, &v)
		b.onDevice(one.ID, v.Workload.Revision)
		b.side.send(t, "workloads_state", "", capable(map[string]any{"id": one.ID, "revision": v.Workload.Revision, "state": "removed"}))
		soon(t, "it is gone", func() bool { status, _ := b.with(b.token, "GET", path, nil, nil); return status == http.StatusNotFound })
	}
	remove("?confirm=true")
	var data struct {
		Kept []struct{ ID, Reference string } `json:"kept_workloads"`
	}
	b.ok("GET", "/kept-workloads", nil, &data)
	if len(data.Kept) != 1 || data.Kept[0].Reference != "customer-1" {
		t.Fatalf("%+v", data)
	}
	b.no("already_exists", "POST", "/workloads", deployment("customer-1", first, nil))
	b.no("conflict", "DELETE", "/blueprints/"+first+"?confirm=true", nil)
	b.ok("POST", "/kept-workloads/"+one.ID+"/restore", nil, &v)
	if v.Workload.ID != one.ID || v.Workload.Reference != "customer-1" {
		t.Fatalf("%+v", v)
	}
	b.report(one.ID, "running", nil)
	remove("?confirm=true")
	b.ok("DELETE", "/kept-workloads/"+one.ID+"?confirm=true", nil, nil)
	soon(t, "the data is to be deleted", func() bool { l := b.side.told(); return len(l) == 1 && l[0].DeleteData })
	b.side.send(t, "workloads_state", "", capable(map[string]any{"id": one.ID, "revision": b.side.told()[0].Revision, "state": "removed"}))
	soon(t, "nothing is left", func() bool {
		b.ok("GET", "/service", nil, &me)
		return me.Usage.Workloads == 0
	})
	b.ok("DELETE", "/blueprints/"+first+"?confirm=true", nil, nil)
	b.ok("DELETE", registry+"?confirm=true", nil, nil)

	got := b.events()
	for _, want := range []string{"account.changed", "credential.created", "blueprint.proposed", "blueprint.approved", "blueprint.revoked", "blueprint.deleted", "registry.saved", "registry.deleted",
		"workload.installed", "workload.stopped", "workload.started", "workload.restarted", "workload.secrets_changed", "workload.changed", "workload.backup_planned", "workload.backup_made",
		"workload.backup_tested", "workload.restored", "workload.backup_deleted", "workload.update_started", "workload.updated", "workload.update_undone", "workload.removed", "workload.brought_back", "workload.data_deleted"} {
		if want != "account.changed" && !slices.Contains(got, want) {
			t.Errorf("the event %s is missing in %v", want, got)
		}
	}

	b.ok("DELETE", "/credential?confirm=true", nil, nil)
	b.no("unauthorized", "GET", "/service", nil)
	for _, op := range operations(b.doc) {
		if !b.used[op.method+" "+op.path] {
			t.Errorf("%s %s was never tried", op.method, op.path)
		}
	}
	b.keepsNoSecrets("very-secret-value-789", "registry-password-1", b.token)
}

// keepsNoSecrets looks for values in everything that core stores.
func (b *serviceBench) keepsNoSecrets(values ...string) {
	b.Helper()
	dump := b.TempDir() + "/dump.db"
	if _, err := testDB.ExecContext(b.Context(), `VACUUM INTO ?`, dump); err != nil {
		b.Fatal(err)
	}
	raw, err := os.ReadFile(dump)
	if err != nil {
		b.Fatal(err)
	}
	if !bytes.Contains(raw, []byte("workload.installed")) {
		b.Fatal("the copy of the database is not complete")
	}
	for _, v := range values {
		if bytes.Contains(raw, []byte(v)) {
			b.Errorf("%s... is in the database", v[:8])
		}
	}
}

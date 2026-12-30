package api

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/vctr/compute-hub/services/core/internal/model"
)

func (b *serviceBench) settings(change func(map[string]any)) {
	b.Helper()
	body := accountBody(b.device.deviceID)
	change(body)
	b.admin("PUT", "/service-accounts/"+b.account, body, http.StatusOK, nil)
}

func TestServiceCredentials(t *testing.T) {
	b := newServiceBench(t)
	get := func(token, code string, header http.Header) {
		t.Helper()
		b.refused(token, code, "GET", "/service", nil, header)
	}
	get("", "unauthorized", nil)
	get("chv_wrong", "unauthorized", nil)
	get(b.token+"x", "unauthorized", nil)
	get(strings.ToUpper(b.token), "unauthorized", nil)
	get(b.token, "unauthorized", http.Header{"Origin": {"http://127.0.0.1:3000"}})
	b.refused(b.token, "not_found", "GET", "/nothing", nil, nil)

	// Sessions and API tokens do not work here.
	res := sendAs(t, b.client, "GET", b.ts.URL+serviceBase+"/service", "", nil)
	decodeBody(t, res, http.StatusUnauthorized, nil)
	var minted struct{ Token string }
	b.admin("POST", "/api-tokens", map[string]any{"name": "x", "scopes": []string{"read:devices"}, "password": adminPassword}, http.StatusCreated, &minted)
	get(minted.Token, "unauthorized", nil)

	// A credential works nowhere else, whatever the route.
	routes := 0
	for _, path := range []string{"/devices", "/me", "/users", "/audit-logs", "/service-accounts", "/api-tokens", "/devices/" + b.device.deviceID + "/workloads", "/agent/releases/manifest", "/agent/security"} {
		res := sendAs(t, http.DefaultClient, "GET", b.ts.URL+"/api/v1"+path, b.token, nil)
		res.Body.Close()
		if res.StatusCode != http.StatusUnauthorized && res.StatusCode != http.StatusNotFound {
			t.Errorf("%s: %d", path, res.StatusCode)
		}
		routes++
	}
	for _, path := range []string{"/api/v1/agent/ws", "/api/v1/agent/workloads/ws", "/api/v1/ws"} {
		if conn, status := dialWorkloads(b.ts, path, b.token); conn != nil {
			t.Errorf("%s: %d", path, status)
		}
	}
	body := map[string]any{"decision": "approved", "password": adminPassword}
	decodeBody(t, sendAs(t, http.DefaultClient, "POST", b.ts.URL+"/api/v1/service-blueprints/x/decision", b.token, body), http.StatusUnauthorized, nil)
	decodeBody(t, sendAs(t, http.DefaultClient, "POST", b.ts.URL+"/api/v1/service-blueprints/x/decision", minted.Token, body), http.StatusUnauthorized, nil)

	// Revoked, and past its end.
	var list struct {
		Accounts []struct{ Credentials []model.ServiceCredential }
	}
	b.admin("GET", "/service-accounts", nil, http.StatusOK, &list)
	first := list.Accounts[0].Credentials[0]
	if first.LastUsedAt == nil {
		t.Error("nobody can see that the credential is in use")
	}
	raw, _ := json.Marshal(list)
	if strings.Contains(string(raw), b.token) {
		t.Error("the list shows the credential")
	}
	second := b.newToken(b.account)
	b.admin("DELETE", "/service-accounts/"+b.account+"/credentials/"+first.ID, nil, http.StatusNoContent, nil)
	get(b.token, "unauthorized", nil)
	b.token = second
	b.ok("GET", "/service", nil, nil)
	if _, err := testDB.Exec(`UPDATE service_credentials SET expires_at = ?`, time.Now().Add(-time.Second).UTC().Format(time.RFC3339Nano)); err != nil {
		t.Fatal(err)
	}
	get(b.token, "unauthorized", nil)

	for _, days := range []int{0, -1, 366} {
		b.admin("POST", "/service-accounts/"+b.account+"/credentials", map[string]any{"expires_in_days": days, "password": adminPassword}, http.StatusBadRequest, nil)
	}
	b.admin("POST", "/service-accounts/"+b.account+"/credentials", map[string]any{"expires_in_days": 5, "password": "wrong"}, http.StatusForbidden, nil)
	for range 40 { // guessing
		if status, _ := b.with("chv_guess", "GET", "/service", nil, nil); status == http.StatusTooManyRequests {
			b.newAndTry()
			return
		}
	}
	t.Error("guessing is not limited")
}

// newAndTry makes sure that somebody who guesses locks nobody else out.
func (b *serviceBench) newAndTry() {
	b.Helper()
	b.token = b.newToken(b.account)
	b.ok("GET", "/service", nil, nil)
}

func TestServiceNetworks(t *testing.T) {
	b := newServiceBench(t)
	from := func(code string, forwarded ...string) {
		t.Helper()
		status, raw := b.with(b.token, "GET", "/service", nil, http.Header{"X-Forwarded-For": forwarded})
		if errorCode(raw) != code {
			t.Errorf("from %v: %d %s, want %q", forwarded, status, raw, code)
		}
	}
	from("") // directly from this server
	from("network_denied", "100.70.1.2")
	b.settings(func(a map[string]any) { a["networks"] = []string{"100.70.1.0/24", "fd7a:115c:a1e0::1"} })
	from("network_denied")
	from("", "100.70.1.2")
	from("", "fd7a:115c:a1e0::1")
	from("", "8.8.8.8, 100.70.1.2") // the last one is what our own proxy saw
	from("network_denied", "100.70.1.2, 8.8.8.8")
	from("network_denied", "100.70.2.2")
	from("network_denied", "fd7a:115c:a1e0::2")
	from("network_denied", "nonsense")
	from("network_denied", "100.70.1.2, ")
	from("network_denied", "8.8.8.8", "100.70.1.2") // two headers: nobody knows whose the last one is

	for _, bad := range []string{"0.0.0.0/0", "::/0", "192.168.1.0/24", "8.8.8.8", "100.0.0.0/8", "fd7a::/16", "10.0.0.1", "", "x"} {
		body := accountBody(b.device.deviceID)
		body["networks"] = []string{bad}
		b.admin("PUT", "/service-accounts/"+b.account, body, http.StatusBadRequest, nil)
	}
	body := accountBody(b.device.deviceID)
	body["networks"] = []string{}
	b.admin("PUT", "/service-accounts/"+b.account, body, http.StatusBadRequest, nil)
}

func TestServiceScopes(t *testing.T) {
	b := newServiceBench(t)
	for _, rt := range testServer.serviceRoutes() {
		if rt.scope == "" {
			continue
		}
		// Everything but the one that is needed. Without the page, which checks a slow password each time.
		scopes, _ := json.Marshal(slices.DeleteFunc(slices.Clone(model.ServiceScopes), func(s string) bool { return s == rt.scope }))
		if _, err := testDB.Exec(`UPDATE service_accounts SET scopes_json = ?`, string(scopes)); err != nil {
			t.Fatal(err)
		}
		path := strings.NewReplacer("{node}", b.device.deviceID, "{workload}", "w", "{blueprint}", "b", "{backup}", "b", "{host}", "h.example.com").Replace(rt.path)
		b.no("scope_denied", rt.method, path, nil)
	}
	body := accountBody()
	body["scopes"] = []string{"nodes:read", "admin"}
	b.admin("PUT", "/service-accounts/"+b.account, body, http.StatusBadRequest, nil)
}

func TestServiceOwnership(t *testing.T) {
	b := newServiceBench(t)
	blueprint := b.approved(gameSpec("1", oldDigest))
	mine := b.deploy("a", blueprint)
	b.report(mine.ID, "running", nil)
	people := b.install(gameApp())

	body := accountBody(b.device.deviceID)
	body["name"] = "Other"
	other := b.newToken(b.newAccount(body))
	for _, rt := range testServer.serviceRoutes() {
		if !strings.Contains(rt.path, "{workload}") && !strings.Contains(rt.path, "{blueprint}") {
			continue
		}
		for _, id := range []string{mine.ID, people.ID} {
			token := other
			path := strings.NewReplacer("{workload}", id, "{blueprint}", blueprint, "{backup}", "20270301-040000").Replace(rt.path) + "?confirm=true"
			if id == people.ID {
				if strings.Contains(rt.path, "{blueprint}") {
					continue
				}
				token = b.token
			}
			req := map[string]any{"confirm": true}
			switch {
			case strings.HasSuffix(rt.path, "/backup-schedule"):
				req = map[string]any{"hour": 3}
			case strings.HasSuffix(rt.path, "/rollback"):
				req["version_id"] = 1
			case strings.HasSuffix(rt.path, "/secrets"):
				req["secrets"] = map[string]string{"admin": "x"}
			case strings.HasSuffix(rt.path, "/update"), rt.method == "PUT":
				req["blueprint_id"] = blueprint
			case strings.HasSuffix(rt.path, "/start"), rt.method == "GET", rt.method == "DELETE":
				req = nil
			}
			var send any
			if req != nil {
				send = req
			}
			b.refused(token, "not_found", rt.method, path, send, nil)
		}
	}
	b.refused(other, "not_found", "POST", "/workloads", deployment("x", blueprint, nil), nil)
	for token, want := range map[string]int{b.token: 1, other: 0} {
		_, raw := b.with(token, "GET", "/workloads", nil, nil)
		var list struct{ Workloads []serviceWorkload }
		if _ = json.Unmarshal(raw, &list); len(list.Workloads) != want {
			t.Errorf("%s", raw)
		}
		_, raw = b.with(token, "GET", "/events?limit=200", nil, nil)
		if strings.Contains(string(raw), "workload.installed") != (want == 1) || strings.Contains(string(raw), people.ID) || strings.Contains(string(raw), "example.com") {
			t.Errorf("events: %s", raw)
		}
	}
	if v := b.get(mine.ID); v.State != "running" {
		t.Fatalf("%+v", v)
	}

	// People keep the last word, and see whose it is.
	soon(t, "the dashboard names the account", func() bool {
		return slices.ContainsFunc(b.list().Workloads, func(w workloadView) bool { return w.ID == mine.ID && w.Service == "Panel" })
	})
	decodeBody(t, sendAs(t, b.client, "PUT", b.url+"/"+mine.ID+"/state", "", map[string]any{"wanted": "stopped", "confirm": true}), http.StatusAccepted, nil)
	if v := b.get(mine.ID); v.DesiredState != "stopped" || v.Revision != 2 {
		t.Fatalf("%+v", v)
	}
	app := gameApp()
	app["name"] = "Changed by hand"
	decodeBody(t, sendAs(t, b.client, "PUT", b.url+"/"+mine.ID, "", app), http.StatusAccepted, nil)
	if v := b.get(mine.ID); v.BlueprintID != nil || v.Reference != "a" {
		t.Fatalf("%+v", v)
	}
	b.no("not_an_update", "POST", "/workloads/"+mine.ID+"/update", map[string]any{"blueprint_id": blueprint, "confirm": true})

	// Deleting the account leaves the workload to them.
	b.admin("DELETE", "/service-accounts/"+b.account, nil, http.StatusBadRequest, nil)
	b.admin("DELETE", "/service-accounts/"+b.account, map[string]any{"confirm": true}, http.StatusNoContent, nil)
	b.no("unauthorized", "GET", "/service", nil)
	i := slices.IndexFunc(b.list().Workloads, func(w workloadView) bool { return w.ID == mine.ID })
	if i < 0 || b.list().Workloads[i].Service != "" {
		t.Fatalf("%+v", b.list().Workloads)
	}
	if len(b.side.told()) != 2 {
		t.Error("the device was told to drop something")
	}
}

func TestServiceNeedsItsSponsor(t *testing.T) {
	b := newServiceBench(t)
	user, second := addUser(t, b.ts, b.client, "second@example.com", model.RoleAdmin)
	blueprint := b.approved(gameSpec("1", oldDigest))
	w := b.deploy("a", blueprint)
	b.report(w.ID, "running", nil)
	works := func() { t.Helper(); b.ok("GET", "/service", nil, nil) }
	body := accountBody(b.device.deviceID)
	body["password"] = "another-long-password-1"
	decodeBody(t, sendAs(t, second, "PUT", b.ts.URL+"/api/v1/service-accounts/"+b.account, "", body), http.StatusOK, nil)
	works()

	// An access rule against the sponsor is one against the account.
	b.admin("POST", "/security/access", map[string]any{"device_id": b.device.deviceID, "user_id": user.ID, "denied": []string{model.PermServices}}, http.StatusCreated, nil)
	b.no("access_denied", "GET", "/workloads/"+w.ID, nil)
	b.no("access_denied", "POST", "/workloads", deployment("b", blueprint, map[string]any{"placement": map[string]any{"node_id": b.device.deviceID}}))
	b.no("no_capacity", "POST", "/workloads", deployment("b", blueprint, nil))
	var nodes struct{ Nodes []any }
	if b.ok("GET", "/nodes", nil, &nodes); len(nodes.Nodes) != 0 {
		t.Fatal(nodes)
	}

	if _, err := testDB.Exec(`UPDATE users SET role = 'operator' WHERE id = ?`, user.ID); err != nil {
		t.Fatal(err)
	}
	b.no("account_disabled", "GET", "/service", nil)
	if _, err := testDB.Exec(`UPDATE users SET role = 'admin', disabled_at = '2026-01-01T00:00:00Z' WHERE id = ?`, user.ID); err != nil {
		t.Fatal(err)
	}
	b.no("account_disabled", "GET", "/service", nil)
	if _, err := testDB.Exec(`DELETE FROM users WHERE id = ?`, user.ID); err != nil {
		t.Fatal(err)
	}
	b.no("account_disabled", "GET", "/service", nil)
	b.settings(func(map[string]any) {}) // the owner takes it over
	works()
	b.admin("POST", "/service-accounts/"+b.account+"/disable", nil, http.StatusNoContent, nil)
	b.no("account_disabled", "GET", "/service", nil)
	b.settings(func(map[string]any) {})
	works()
	b.admin("PUT", "/service-accounts/enabled", map[string]any{"enabled": false}, http.StatusNoContent, nil)
	b.no("service_api_disabled", "GET", "/service", nil)
	b.admin("PUT", "/service-accounts/enabled", map[string]any{"enabled": true}, http.StatusForbidden, nil)

	// None of this touched what runs.
	if l := b.side.told(); len(l) != 1 || l[0].Wanted != "running" || l[0].Revision != 1 {
		t.Fatalf("%+v", l)
	}

	_, operator := addUser(t, b.ts, b.client, "operator@example.com", model.RoleOperator)
	decodeBody(t, sendAs(t, operator, "GET", b.ts.URL+"/api/v1/service-accounts", "", nil), http.StatusForbidden, nil)
	decodeBody(t, sendAs(t, operator, "POST", b.ts.URL+"/api/v1/service-blueprints/"+blueprint+"/decision", "", map[string]any{"decision": "revoked"}), http.StatusForbidden, nil)
	b.admin("POST", "/service-accounts", func() map[string]any { a := accountBody(); a["name"], a["password"] = "Third", "wrong"; return a }(), http.StatusForbidden, nil)
	b.admin("POST", "/service-accounts", accountBody(), http.StatusConflict, nil) // the name
}

func TestServiceNodes(t *testing.T) {
	b := newServiceBench(t)
	o := b.second("other")
	otherSide := o.enroll()
	otherSide.answer = b.deviceAnswers
	rep := capable()
	rep["memory_mb"] = 16384
	otherSide.send(t, "workloads_state", "", rep)
	soon(t, "the other device is ready", func() bool { return len(o.list().Account.Features) > 0 })
	o.allowUDP()
	blueprint := b.approved(gameSpec("1", oldDigest))
	there := map[string]any{"placement": map[string]any{"node_id": o.device.deviceID}}

	// It was not given to the account.
	b.no("not_found", "GET", "/nodes/"+o.device.deviceID, nil)
	b.no("not_found", "POST", "/workloads", deployment("a", blueprint, there))
	b.no("not_found", "GET", "/nodes/"+o.device.deviceID+"/registries", nil)
	if w := b.deploy("a", blueprint); w.NodeID != b.device.deviceID {
		t.Fatalf("%+v", w)
	}

	b.settings(func(a map[string]any) { a["devices"] = []string{b.device.deviceID, o.device.deviceID} })
	w := b.deploy("b", blueprint) // more memory
	if w.NodeID != o.device.deviceID {
		t.Fatalf("%+v", w)
	}
	b.no("no_capacity", "POST", "/workloads", deployment("c", blueprint, map[string]any{"placement": map[string]any{"node_labels": []string{"fast"}}}))
	b.admin("PUT", "/devices/"+b.device.deviceID+"/labels", map[string]any{"tags": []string{"fast"}}, http.StatusOK, nil)
	var c struct{ Workload serviceWorkload }
	b.ok("POST", "/workloads", deployment("c", blueprint, map[string]any{"placement": map[string]any{"node_labels": []string{"fast"}}}), &c)
	if c.Workload.NodeID != b.device.deviceID || c.Workload.Endpoints[1].Port != 27016 {
		t.Fatalf("%+v", c.Workload)
	}

	// Taken away again: its workloads go on, but not for this account.
	b.settings(func(map[string]any) {})
	b.no("not_found", "GET", "/workloads/"+w.ID, nil)
	b.no("not_found", "POST", "/workloads/"+w.ID+"/stop", yes)
	if len(otherSide.told()) != 1 || otherSide.told()[0].Wanted != "running" {
		t.Fatalf("%+v", otherSide.told())
	}

	b.side.conn.CloseNow()
	soon(t, "the node is offline", func() bool {
		var n struct{ Node serviceNodeView }
		b.ok("GET", "/nodes/"+b.device.deviceID, nil, &n)
		return n.Node.Status == "offline"
	})
	b.no("node_offline", "POST", "/workloads", deployment("d", blueprint, map[string]any{"placement": map[string]any{"node_id": b.device.deviceID}}))
	b.no("no_capacity", "POST", "/workloads", deployment("d", blueprint, nil))
	b.no("node_offline", "GET", "/workloads/"+c.Workload.ID+"/logs", nil)
}

func TestServiceQuota(t *testing.T) {
	b := newServiceBench(t)
	blueprint := b.approved(gameSpec("1", oldDigest))
	limit := func(change func(*model.ServiceQuota)) {
		t.Helper()
		b.settings(func(a map[string]any) { q := allQuota; change(&q); a["quota"] = q })
	}
	for what, change := range map[string]func(*model.ServiceQuota){
		"workloads": func(q *model.ServiceQuota) { q.Workloads = 0 }, "memory": func(q *model.ServiceQuota) { q.MemoryMB = 511 }, "cores": func(q *model.ServiceQuota) { q.CPUs = 0.9 },
		"processes": func(q *model.ServiceQuota) { q.PIDs = 255 }, "ports": func(q *model.ServiceQuota) { q.Ports = 1 },
	} {
		limit(change)
		if _, raw := b.with(b.token, "POST", "/workloads", deployment("a", blueprint, nil), nil); errorCode(raw) != "quota_exceeded" {
			t.Errorf("%s: %s", what, raw)
		}
	}
	limit(func(q *model.ServiceQuota) { q.MemoryMB = 1024 })
	w := b.deploy("a", blueprint)
	b.no("quota_exceeded", "POST", "/workloads", deployment("b", blueprint, map[string]any{"resources": map[string]any{"server": map[string]any{"memory_mb": 600}}}))
	b.no("quota_exceeded", "PUT", "/workloads/"+w.ID, map[string]any{"blueprint_id": blueprint, "parameters": map[string]string{"players": "1"}, "resources": map[string]any{"server": map[string]any{"memory_mb": 1025}}, "confirm": true})
	b.ok("POST", "/workloads/"+w.ID+"/stop", yes, nil)
	b.no("quota_exceeded", "POST", "/workloads", deployment("b", blueprint, map[string]any{"resources": map[string]any{"server": map[string]any{"memory_mb": 600}}})) // stopped ones count too
	b.deploy("b", blueprint)

	// At the same time, only as many as there is room for.
	limit(func(q *model.ServiceQuota) { q.Workloads = 3 })
	done := make(chan int)
	for i := range 6 {
		go func() {
			raw, _ := json.Marshal(deployment(fmt.Sprint("p", i), blueprint, nil))
			req, _ := http.NewRequest("POST", b.ts.URL+serviceBase+"/workloads", strings.NewReader(string(raw)))
			req.Header.Set("Authorization", "Bearer "+b.token)
			res, err := http.DefaultClient.Do(req)
			if err != nil {
				done <- 0
				return
			}
			res.Body.Close()
			done <- res.StatusCode
		}()
	}
	worked := 0
	for range 6 {
		switch status := <-done; status {
		case http.StatusAccepted:
			worked++
		case http.StatusConflict:
		default:
			t.Error(status)
		}
	}
	if worked != 1 {
		t.Errorf("%d of 6 got through", worked)
	}

	// Data is only known afterwards.
	limit(func(q *model.ServiceQuota) { q.DataMB = 10 })
	b.report(w.ID, "stopped", map[string]any{"data_bytes": 11 << 20})
	b.no("quota_exceeded", "POST", "/workloads/"+w.ID+"/start", nil)
	b.no("quota_exceeded", "POST", "/workloads/"+w.ID+"/backups", yes)
	b.no("quota_exceeded", "POST", "/workloads", deployment("z", blueprint, nil))
	b.ok("DELETE", "/workloads/"+w.ID+"?confirm=true&delete_data=true", nil, nil)
}

func TestServiceRevisions(t *testing.T) {
	b := newServiceBench(t)
	blueprint := b.approved(gameSpec("1", oldDigest))
	path := "/workloads/" + b.deploy("a", blueprint).ID
	match := func(v string) http.Header { return http.Header{"If-Match": {v}} }
	for _, c := range []struct{ method, path string }{{"POST", "/start"}, {"DELETE", "?confirm=true"}} {
		b.refused(b.token, "revision_mismatch", c.method, path+c.path, nil, match("7"))
		b.refused(b.token, "invalid_request", c.method, path+c.path, nil, match("abc"))
	}
	for _, c := range []struct {
		method, path string
		body         any
	}{
		{"POST", "/stop", yes}, {"POST", "/restart", yes}, {"PUT", "/secrets", map[string]any{"secrets": map[string]string{"admin": "x"}, "confirm": true}},
		{"PUT", "/backup-schedule", map[string]any{"hour": 1}}, {"POST", "/update", map[string]any{"blueprint_id": blueprint, "confirm": true}},
		{"POST", "/rollback", map[string]any{"version_id": 1, "confirm": true}}, {"PUT", "", map[string]any{"blueprint_id": blueprint, "parameters": map[string]string{"players": "2"}, "confirm": true}},
	} {
		b.refused(b.token, "revision_mismatch", c.method, path+c.path, c.body, match(`"7"`))
	}
	if b.wasAsked("workload_secrets") {
		n := 0
		b.mu.Lock()
		for _, a := range b.asked {
			if a == "workload_secrets" {
				n++
			}
		}
		b.mu.Unlock()
		if n != 1 {
			t.Error("the device got secrets of a refused change")
		}
	}
	if status, raw := b.with(b.token, "POST", path+"/stop", yes, match(`"1"`)); status != http.StatusAccepted {
		t.Fatalf("%d %s", status, raw)
	}
	b.refused(b.token, "revision_mismatch", "POST", path+"/start", nil, match("1"))
}

// Whatever a blueprint asks for, it is held to the rules of every workload.
func TestServiceBlueprintRules(t *testing.T) {
	b := newServiceBench(t)
	container := func(change func(c map[string]any)) map[string]any {
		s := gameSpec("1", oldDigest)
		change(s["containers"].([]map[string]any)[0])
		return s
	}
	parameter := func(p map[string]any) map[string]any {
		s := gameSpec("1", oldDigest)
		s["parameters"] = []map[string]any{p}
		return s
	}
	for what, spec := range map[string]map[string]any{
		"no digest":    container(func(c map[string]any) { c["image"] = "registry.example.com/team/game:1" }),
		"privileged":   container(func(c map[string]any) { c["privileged"] = true }),
		"capabilities": container(func(c map[string]any) { c["cap_add"] = []string{"SYS_ADMIN"} }),
		"host folder":  container(func(c map[string]any) { c["volumes"] = []map[string]string{{"name": "/etc", "path": "/data"}} }),
		"runtime socket": container(func(c map[string]any) {
			c["volumes"] = []map[string]string{{"name": "../run", "path": "/run/podman.sock"}}
		}),
		"host network":           container(func(c map[string]any) { c["network"] = "host" }),
		"injected line":          container(func(c map[string]any) { c["env"] = map[string]string{"A": "x\nPodmanArgs=--privileged"} }),
		"systemd specifier":      container(func(c map[string]any) { c["args"] = []string{"%h"} }),
		"no limits":              container(func(c map[string]any) { c["resources"] = map[string]any{"memory_mb": 0, "cpus": 0, "pids": 0} }),
		"sctp":                   container(func(c map[string]any) { c["ports"] = []map[string]any{{"port": 1, "protocol": "sctp"}} }),
		"bad health":             container(func(c map[string]any) { c["health"] = map[string]any{"command": []string{"sh", "-c", "a b; c"}} }),
		"no pattern":             parameter(map[string]any{"key": "a", "container": "server", "env": "A", "type": "string"}),
		"pattern that ends ours": parameter(map[string]any{"key": "a", "container": "server", "env": "A", "type": "string", "pattern": "a)|(.*"}),
		"overrides a setting":    parameter(map[string]any{"key": "a", "container": "server", "env": "MODE", "type": "string", "pattern": ".*"}),
		"overrides a secret":     parameter(map[string]any{"key": "a", "container": "server", "env": "ADMIN_PASSWORD", "type": "string", "pattern": ".*"}),
	} {
		if _, raw := b.with(b.token, "POST", "/blueprints", spec, nil); errorCode(raw) != "invalid_request" {
			t.Errorf("%s: %s", what, raw)
		}
	}

	root := gameSpec("root", oldDigest)
	c := root["containers"].([]map[string]any)[0]
	delete(c, "user")
	c["root"] = true
	id := b.propose(root)
	b.decide(id, "approved", http.StatusBadRequest)
	b.admin("POST", "/service-blueprints/"+id+"/decision", map[string]any{"decision": "approved", "allow_root": true, "password": "wrong"}, http.StatusForbidden, nil)
	b.admin("POST", "/service-blueprints/"+id+"/decision", map[string]any{"decision": "approved", "allow_root": true, "password": adminPassword}, http.StatusNoContent, nil)
	b.decide(id, "rejected", http.StatusConflict)

	blueprint := b.approved(gameSpec("1", oldDigest))
	for what, more := range map[string]map[string]any{
		"a value outside the pattern": {"parameters": map[string]string{"players": "1", "title": "x\nExec=sh"}},
		"a number out of range":       {"parameters": map[string]string{"players": "65"}},
		"a missing answer":            {"parameters": map[string]string{}},
		"an unknown parameter":        {"parameters": map[string]string{"players": "1", "MODE": "x"}},
		"an unknown secret":           {"secrets": map[string]string{"admin": "x", "root": "y"}},
		"an unknown container":        {"resources": map[string]any{"db": map[string]any{"memory_mb": 64}}},
		"no limit":                    {"resources": map[string]any{"server": map[string]any{"memory_mb": 0}}},
		"an image":                    {"image": "docker.io/evil/x" + newDigest},
	} {
		if _, raw := b.with(b.token, "POST", "/workloads", deployment("x", blueprint, more), nil); errorCode(raw) != "invalid_request" {
			t.Errorf("%s: %s", what, raw)
		}
	}
	if len(b.side.told()) != 0 {
		t.Fatal("something was installed")
	}

	// Revoking stops nothing, but nothing starts with it either.
	w := b.deploy("a", blueprint)
	b.report(w.ID, "running", nil)
	b.decide(blueprint, "revoked", http.StatusNoContent)
	if v := b.get(w.ID); v.State != "running" {
		t.Fatalf("%+v", v)
	}
	b.no("blueprint_not_approved", "POST", "/workloads", deployment("b", blueprint, nil))
	b.no("blueprint_not_approved", "POST", "/workloads/"+w.ID+"/restart", yes)
	b.ok("POST", "/workloads/"+w.ID+"/stop", yes, nil)
	b.no("blueprint_not_approved", "POST", "/workloads/"+w.ID+"/start", nil)

	// The owner of the device decides on images, whatever was approved.
	b.decide(blueprint, "approved", http.StatusNoContent)
	rep := capable(map[string]any{"id": w.ID, "revision": 2, "state": "stopped"})
	rep["own_images"] = false
	b.side.send(t, "workloads_state", "", rep)
	soon(t, "the owner took the permission back", func() bool { return !b.list().Account.OwnImages })
	b.no("node_not_ready", "POST", "/workloads", deployment("b", blueprint, map[string]any{"placement": map[string]any{"node_id": b.device.deviceID}}))
}

// An administrator opened a port for one program. A service cannot put another behind it.
func TestServiceCannotReuseReach(t *testing.T) {
	b := newServiceBench(t)
	first := b.approved(gameSpec("1", oldDigest))
	w := b.deploy("a", first)
	if _, err := testDB.Exec(`UPDATE workloads SET access_json = replace(access_json, '"name":"Game"', '"name":"Game","reach":"public"') WHERE id = ?`, w.ID); err != nil {
		t.Fatal(err)
	}
	reach := func() string { return b.get(w.ID).Endpoints[1].Reach }
	if reach() != "public" {
		t.Fatal(reach())
	}
	change := func(id string) {
		t.Helper()
		b.ok("PUT", "/workloads/"+w.ID, map[string]any{"blueprint_id": id, "parameters": map[string]string{"players": "2"}, "confirm": true}, nil)
	}
	if change(first); reach() != "public" {
		t.Error("the same program lost it")
	}
	spec := gameSpec("other", oldDigest)
	spec["containers"].([]map[string]any)[0]["image"] = "registry.example.com/team/shell" + oldDigest
	if change(b.approved(spec)); reach() != "tailnet" {
		t.Error("another program is open to the public now")
	}
}

func TestServiceSecretsStayOnTheDevice(t *testing.T) {
	b := newServiceBench(t)
	blueprint := b.approved(gameSpec("1", oldDigest))
	b.refuse = "no space for " + "it"
	b.no("node_error", "POST", "/workloads", deployment("a", blueprint, map[string]any{"placement": map[string]any{"node_id": b.device.deviceID}}))
	if len(b.side.told()) != 0 {
		t.Fatal("installed without its secrets")
	}
	w := b.deploy("a", blueprint)
	_, raw := b.with(b.token, "GET", "/workloads/"+w.ID, nil, nil)
	if strings.Contains(string(raw), secretValue) {
		t.Error("the answer has a secret")
	}
	list := sendAs(t, b.client, "GET", b.url, "", nil)
	raw, _ = io.ReadAll(list.Body)
	list.Body.Close()
	if strings.Contains(string(raw), secretValue) {
		t.Error("the dashboard shows a secret")
	}
	b.keepsNoSecrets(secretValue, b.token)

	// A login that somebody else saved stays as it is.
	path := "/nodes/" + b.device.deviceID + "/registries/registry.example.com"
	rep := capable()
	rep["registries"] = []map[string]string{{"host": "registry.example.com", "username": "ann"}}
	b.side.send(t, "workloads_state", "", rep)
	soon(t, "the login is known", func() bool {
		_, raw := b.with(b.token, "PUT", path, map[string]any{"username": "robot", "password": "p"}, nil)
		return errorCode(raw) == "registry_conflict"
	})
	b.no("not_found", "DELETE", path+"?confirm=true", nil)
}

func TestServiceRequestsAreLimited(t *testing.T) {
	b := newServiceBench(t)
	for range serviceRate {
		if _, ok := testServer.services.calls.begin(b.account); !ok {
			break
		}
	}
	b.no("rate_limited", "GET", "/service", nil)

	// Refusals are noted, but cannot fill the log.
	b2 := newServiceBench(t)
	b2.admin("POST", "/service-accounts/"+b2.account+"/disable", nil, http.StatusNoContent, nil)
	for range 60 {
		b2.no("account_disabled", "GET", "/service", nil)
	}
	n := 0
	if err := testDB.QueryRow(`SELECT count(*) FROM audit_logs WHERE action = 'service.denied'`).Scan(&n); err != nil || n == 0 || n > 25 {
		t.Errorf("%d entries, %v", n, err)
	}
}

func TestServicePages(t *testing.T) {
	b := newServiceBench(t)
	ids := []string{}
	for i := range 5 {
		ids = append(ids, b.propose(gameSpec(fmt.Sprint(i), oldDigest)))
	}
	slices.Reverse(ids)
	got, cursor := []string{}, ""
	for range 10 {
		var page struct {
			Blueprints []blueprintView
			Next       *string `json:"next_cursor"`
		}
		b.ok("GET", "/blueprints?limit=2&cursor="+cursor, nil, &page)
		for _, p := range page.Blueprints {
			got = append(got, p.ID)
		}
		if page.Next == nil {
			break
		}
		cursor = *page.Next
	}
	if !slices.Equal(got, ids) {
		t.Errorf("%v, want %v", got, ids)
	}
	for _, bad := range []string{"0", "201", "x"} {
		b.no("invalid_request", "GET", "/workloads?limit="+bad, nil)
	}
	b.no("invalid_request", "GET", "/events?after=x", nil)
}

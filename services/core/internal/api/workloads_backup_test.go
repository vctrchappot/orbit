package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/vctr/compute-hub/services/core/internal/model"
	"github.com/vctr/compute-hub/services/core/internal/store"
)

func TestWorkloadBackups(t *testing.T) {
	b := newWorkloadBench(t)
	side := b.enroll()
	var mu sync.Mutex
	asked := []string{}
	side.answer = func(kind string, params json.RawMessage) any {
		var p struct{ ID, Action, Backup string }
		_ = json.Unmarshal(params, &p)
		mu.Lock()
		defer mu.Unlock()
		asked = append(asked, kind+" "+p.Action+" "+p.Backup)
		switch {
		case kind == "workload_backups":
			return map[string]any{"backups": []map[string]any{{"id": "20270301-040000", "kind": "daily", "bytes": 5, "created_at": "2027-03-01T04:00:00Z"}}}
		case p.Action == "test":
			return map[string]any{"error": "stop another application first"}
		}
		return map[string]any{}
	}
	side.send(t, "workloads_state", "", report(8192))
	var made struct{ Workload workloadView }
	decodeBody(t, sendAs(t, b.client, "POST", b.url, "", map[string]any{"template": "minecraft", "options": map[string]string{"players": "Ann"}, "accept_license": true}), http.StatusAccepted, &made)
	if w := made.Workload; w.BackupHour == nil || *w.BackupHour != defaultBackupHour || !w.HasData {
		t.Fatalf("%+v", w)
	}
	soon(t, "the agent gets the hour", func() bool {
		l := side.told()
		return len(l) == 1 && l[0].BackupHour != nil && *l[0].BackupHour == defaultBackupHour
	})
	all := b.url + "/" + made.Workload.ID + "/backups"
	one := all + "/20270301-040000"
	yes := map[string]any{"confirm": true}

	_, viewer := addUser(t, b.ts, b.client, "viewer@example.com", model.RoleViewer)
	_, operator := addUser(t, b.ts, b.client, "operator@example.com", model.RoleOperator)
	for _, c := range []struct {
		who         *http.Client
		method, url string
		body        any
		want        int
	}{
		{viewer, "GET", all, nil, http.StatusForbidden},
		{viewer, "POST", all, yes, http.StatusForbidden},
		{operator, "GET", all, nil, http.StatusOK},
		{operator, "POST", all, nil, http.StatusBadRequest},
		{operator, "POST", all, yes, http.StatusAccepted},
		{operator, "POST", one + "/test", nil, http.StatusConflict},
		{operator, "POST", one + "/restore", yes, http.StatusForbidden},
		{operator, "DELETE", one, yes, http.StatusForbidden},
		{operator, "PUT", all, map[string]any{"hour": 5}, http.StatusForbidden},
		{b.client, "POST", one + "/restore", map[string]any{}, http.StatusBadRequest},
		{b.client, "POST", one + "/restore", yes, http.StatusAccepted},
		{b.client, "POST", all + "/..%2F..%2Fx/restore", yes, http.StatusNotFound},
		{b.client, "DELETE", one, yes, http.StatusAccepted},
		{b.client, "PUT", all, map[string]any{"hour": 24}, http.StatusBadRequest},
		{&http.Client{}, "GET", all, nil, http.StatusUnauthorized},
	} {
		decodeBody(t, sendAs(t, c.who, c.method, c.url, "", c.body), c.want, nil)
	}
	mu.Lock()
	got := strings.Join(asked, "|")
	mu.Unlock()
	if want := "workload_backups  |workload_backup create |workload_backup test 20270301-040000|workload_backup restore 20270301-040000|workload_backup delete 20270301-040000"; got != want {
		t.Errorf("the device was asked\n%s, want\n%s", got, want)
	}

	var planned struct{ Workload workloadView }
	decodeBody(t, sendAs(t, b.client, "PUT", all, "", map[string]any{"hour": nil}), http.StatusOK, &planned)
	if planned.Workload.BackupHour != nil {
		t.Error("the daily backup is still planned")
	}
	soon(t, "the agent gets the plan", func() bool { l := side.told(); return l[0].BackupHour == nil && l[0].Revision == 2 })

	// What goes wrong becomes a message, and so does the end of it.
	ctx, s := context.Background(), testServer
	find := func() findings {
		out, err := s.findProblems(ctx, time.Now(), time.Now(), map[string]store.AlertState{})
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	app := "app:" + b.device.deviceID + ":" + made.Workload.ID
	backup := strings.Replace(app, "app:", "app-backup:", 1)
	state := func(more map[string]any) {
		more["id"], more["revision"] = made.Workload.ID, 2
		side.send(t, "workloads_state", "", report(8192, more))
	}
	state(map[string]any{"state": "failed", "message": "It ended with an error", "backup_problem": "there is not enough space"})
	soon(t, "both problems are found", func() bool { p := find().problems; return p[app].Body != "" && p[backup].Body != "" })
	state(map[string]any{"state": "backing_up", "last_backup": "2027-03-01T04:00:00Z"})
	soon(t, "a backup is not a failure", func() bool {
		f := find()
		return f.problems[app].Title == "" && f.unknown[app] && f.problems[backup].Title == ""
	})
	if v := b.list().Workloads[0]; v.State != "backing_up" || v.LastBackup == nil {
		t.Errorf("%+v", v)
	}
	if m, ok := s.clearedMessage(ctx, backup); !ok || !strings.HasPrefix(m.Title, "Backups of ") {
		t.Errorf("%+v", m)
	}
	side.conn.CloseNow()
	soon(t, "an absent device says nothing", func() bool { f := find(); return f.unknown[app] && f.unknown[backup] })
}

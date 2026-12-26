package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/vctr/compute-hub/services/core/internal/auth"
	"github.com/vctr/compute-hub/services/core/internal/model"
	"github.com/vctr/compute-hub/services/core/internal/notify"
	"github.com/vctr/compute-hub/services/core/internal/push"
	"github.com/vctr/compute-hub/services/core/internal/store"
)

const (
	testP256dh = "BCVxsr7N_eNgVRqvHtD0zTZsEc6-VV-JvLexhqUzORcxaOzi6-AYWXvTBHm4bjyPjs7Vd8pZGH6SRpkNtoIAiw4"
	testAuth   = "BTBZMqHH6r4Tts7J_aSIgg"
)

// fakePush records titles instead of sending.
type fakePush struct {
	mu     sync.Mutex
	titles []string
	bodies []string
	fail   []error
}

func (f *fakePush) PublicKey() string { return "key" }
func (f *fakePush) Send(_ context.Context, _ push.Subscription, payload []byte, _ string, _ time.Duration) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.fail) > 0 {
		err := f.fail[0]
		f.fail = f.fail[1:]
		return err
	}
	var m struct{ Title, Body string }
	_ = json.Unmarshal(payload, &m)
	f.titles, f.bodies = append(f.titles, m.Title), append(f.bodies, m.Body)
	return nil
}

// take waits for started deliveries and returns what arrived since the last call.
func (f *fakePush) take(s *Server) []string {
	s.notify.Wait()
	f.mu.Lock()
	defer f.mu.Unlock()
	out := f.titles
	f.titles, f.bodies = nil, nil
	return out
}

func subscribeBody(endpoint string) map[string]any {
	return map[string]any{"endpoint": endpoint, "keys": map[string]any{"p256dh": testP256dh, "auth": testAuth}, "label": "iPhone"}
}

func request(t *testing.T, client *http.Client, method, url string) int {
	t.Helper()
	req, _ := http.NewRequest(method, url, nil)
	res, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	return res.StatusCode
}

func TestPushSettingsAndDelivery(t *testing.T) {
	ts, client, _, st := newTestServer(t)
	api := ts.URL + "/api/v1/notifications"
	if code := request(t, client, "GET", api); code != http.StatusUnauthorized {
		t.Fatalf("signed out: %d", code)
	}
	loginAsOwner(t, ts, client)
	srv, fake := testServer, &fakePush{}
	srv.notify.Push, srv.notify.RetryAfter = fake, time.Millisecond
	now := time.Date(2026, 12, 25, 12, 0, 0, 0, time.Local)
	srv.notify.Now = func() time.Time { return now }

	decodeBody(t, postJSON(t, client, api+"/subscriptions", subscribeBody("https://192.168.1.1/x")), http.StatusBadRequest, nil)
	var made struct{ ID string }
	decodeBody(t, postJSON(t, client, api+"/subscriptions", subscribeBody("https://web.push.apple.com/one")), http.StatusCreated, &made)

	// The browser's address is a secret: it must not come back.
	res, _ := client.Get(api)
	var raw json.RawMessage
	decodeBody(t, res, http.StatusOK, &raw)
	if !strings.Contains(string(raw), made.ID) || strings.Contains(string(raw), "push.apple.com") || strings.Contains(string(raw), testAuth) {
		t.Fatalf("settings: %s", raw)
	}

	ctx := context.Background()
	say := func(kind, title string) { _ = srv.notify.Send(ctx, notify.Message{Kind: kind, Title: title}) }
	say(model.NotifyCI, "one")
	if got := fake.take(srv); !slices.Equal(got, []string{"one"}) {
		t.Fatalf("got %v", got)
	}

	// Muted kinds stay silent, unknown ones are dropped, quiet hours need two times.
	if code := putJSON(t, client, api+"/preferences", map[string]any{"muted": []string{"ci", "nonsense"}, "quiet_from": "22:00", "quiet_to": ""}); code != http.StatusBadRequest {
		t.Fatalf("half quiet hours: %d", code)
	}
	if code := putJSON(t, client, api+"/preferences", map[string]any{"muted": []string{"ci", "nonsense"}, "quiet_from": "22:00", "quiet_to": "07:00"}); code != http.StatusOK {
		t.Fatalf("preferences: %d", code)
	}
	say(model.NotifyCI, "muted")
	say(model.NotifyDevice, "day")
	if got := fake.take(srv); !slices.Equal(got, []string{"day"}) {
		t.Fatalf("got %v", got)
	}

	// At night messages wait, and come as one afterwards, once.
	now = time.Date(2026, 12, 26, 2, 0, 0, 0, time.Local)
	say(model.NotifyDevice, "night 1")
	say(model.NotifyServer, "night 2")
	srv.notify.ReleaseHeld(ctx)
	if got := fake.take(srv); len(got) != 0 {
		t.Fatalf("sent at night: %v", got)
	}
	now = now.Add(6 * time.Hour)
	srv.notify.ReleaseHeld(ctx)
	srv.notify.Wait()
	if len(fake.bodies) != 1 || fake.bodies[0] != "night 1\nnight 2" {
		t.Fatalf("summary: %v", fake.bodies)
	}
	fake.take(srv)
	srv.notify.ReleaseHeld(ctx)
	if got := fake.take(srv); len(got) != 0 {
		t.Fatalf("sent twice: %v", got)
	}

	// A busy push service gets another try, a final refusal is shown.
	fake.fail = []error{&push.SendError{Text: "busy", Retry: true}}
	say(model.NotifyDevice, "retried")
	if got := fake.take(srv); !slices.Equal(got, []string{"retried"}) {
		t.Fatalf("got %v", got)
	}
	fake.fail = []error{&push.SendError{Text: "refused"}}
	say(model.NotifyDevice, "refused")
	fake.take(srv)
	u, _, err := st.GetUserByEmail(ctx, "owner@example.com")
	if err != nil {
		t.Fatal(err)
	}
	if subs, _ := st.PushSubscriptions(ctx, u.ID); len(subs) != 1 || subs[0].LastError != "refused" {
		t.Fatalf("subscriptions: %+v", subs)
	}

	// Another user can neither see, test nor remove it.
	hash, _ := auth.HashPassword("another-strong-password")
	other, err := st.CreateUser(ctx, "viewer@example.com", "Viewer", hash, model.RoleViewer)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.DeletePushSubscription(ctx, other.ID, made.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("foreign delete: %v", err)
	}

	if code := request(t, client, "POST", api+"/subscriptions/"+made.ID+"/test"); code != http.StatusNoContent {
		t.Fatalf("test message: %d", code)
	}
	fake.fail = []error{push.ErrGone}
	if code := request(t, client, "POST", api+"/subscriptions/"+made.ID+"/test"); code != http.StatusGone {
		t.Fatalf("gone: %d", code)
	}
	if code := request(t, client, "DELETE", api+"/subscriptions/"+made.ID); code != http.StatusNotFound {
		t.Fatalf("an ended subscription must be removed: %d", code)
	}
}

func TestAlertsSayOnceWhatIsWrongAndWhenItIsOver(t *testing.T) {
	ts, client, _, st := newTestServer(t)
	loginAsOwner(t, ts, client)
	ctx := context.Background()
	srv, fake := testServer, &fakePush{}
	srv.notify.Push = fake
	decodeBody(t, postJSON(t, client, ts.URL+"/api/v1/notifications/subscriptions", subscribeBody("https://web.push.apple.com/one")), http.StatusCreated, nil)

	dir := t.TempDir()
	srv.cfg.DBPath, srv.cfg.UpdatesDir = filepath.Join(dir, "orbit.db"), filepath.Join(dir, "updates")
	caps := map[string]any{"actions": []string{"ping_agent"}, "service_control_enabled": true}
	box := enrollAndConnect(t, ts, client, "Box", caps)
	beat := func(usedPercent int64, app string) {
		box.send(t, "heartbeat", "", map[string]any{
			"agent_version": "0.3.0", "os": "linux", "arch": "amd64", "capabilities": caps,
			"disk_total_bytes": int64(100e9), "disk_used_bytes": usedPercent * 1e9,
			"services": []map[string]any{{"id": "app", "name": "Apps", "status": "running", "controls": []string{"start"},
				"apps": []map[string]any{{"id": "editor", "name": "Editor", "kind": "app", "state": app}}}},
		})
	}
	start := time.Now()
	at := start.Add(time.Hour)
	check := func(want ...string) {
		t.Helper()
		srv.checkAlerts(ctx, at, start)
		got := fake.take(srv)
		slices.Sort(got)
		slices.Sort(want)
		if !slices.Equal(got, want) {
			t.Fatalf("got %q, want %q", got, want)
		}
	}

	beat(50, "running")
	check()
	beat(93, "running")
	check() // not yet: it has to last
	at = at.Add(6 * time.Minute)
	check("The disk of Box is almost full")
	check()
	beat(88, "running") // at the edge: still the same problem
	check()
	beat(60, "running")
	check("Box has disk space again")
	check()

	// A program Orbit could not bring back.
	if err := st.SetWatch(ctx, box.deviceID, "app", "editor", true); err != nil {
		t.Fatal(err)
	}
	beat(60, "stopped")
	check() // restarts are still being tried
	if err := st.SetWatchAttempts(ctx, store.Watch{DeviceID: box.deviceID, Service: "app", Target: "editor", Attempts: 3, LastAttempt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	check()
	at = at.Add(2 * time.Minute)
	check("Editor stopped on Box")
	_ = st.SetWatchAttempts(ctx, store.Watch{DeviceID: box.deviceID, Service: "app", Target: "editor", Attempts: 1, LastAttempt: time.Now()})
	check() // a new round of restarts is no news
	beat(60, "running")
	check("Editor runs again on Box")

	// A service of the system: Orbit only watches it.
	units := func(state string) {
		list := []map[string]any{{"id": "cron.service", "name": "Cron", "state": "running"}, {"id": "bad/name", "state": "running"}}
		if state != "" {
			list = append(list, map[string]any{"id": "panel.service", "name": "Panel", "state": state, "main": true})
		}
		box.send(t, "heartbeat", "", map[string]any{
			"agent_version": "0.3.0", "os": "linux", "arch": "amd64", "disk_total_bytes": int64(100e9), "disk_used_bytes": int64(60e9),
			"capabilities": map[string]any{"actions": []string{"ping_agent", "service_start"}, "service_control_enabled": true},
			"services":     []map[string]any{{"id": "system", "name": "System services", "status": "running", "units": list}},
		})
	}
	watch := func(target string) int {
		body, _ := json.Marshal(map[string]any{"service": "system", "target": target, "enabled": true})
		req, _ := http.NewRequest("PUT", ts.URL+"/api/v1/devices/"+box.deviceID+"/watches", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		res, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		return res.StatusCode
	}
	units("running")
	check()
	if a, b, c := watch("panel.service"), watch("other.service"), watch("bad/name"); a != 204 || b != 409 || c != 409 {
		t.Fatalf("watch: %d %d %d", a, b, c)
	}
	units("failed")
	check() // it has to last
	at = at.Add(2 * time.Minute)
	check("Panel stopped on Box")
	units("running")
	check("Panel runs again on Box")
	units("") // stopped by hand: the device no longer names it
	check()
	at = at.Add(2 * time.Minute)
	check("panel stopped on Box")
	units("running")
	check("Panel runs again on Box")
	if busy, err := st.HasInFlightAction(ctx, box.deviceID, "service_start"); err != nil || busy {
		t.Fatalf("a service of the system must never be started: %v %v", busy, err)
	}

	// The daily backup, made outside the server.
	backups := filepath.Join(dir, "backups")
	_ = os.MkdirAll(backups, 0o700)
	file := filepath.Join(backups, "orbit-2026-12-20.db")
	_ = os.WriteFile(file, nil, 0o600)
	_ = os.Chtimes(file, at.Add(-48*time.Hour), at.Add(-48*time.Hour))
	check()
	at = at.Add(31 * time.Minute)
	check("The daily backup is missing")
	_ = os.Chtimes(file, at, at)
	check("Backups work again")

	// CI: old failures are no news, and one run is one message.
	job := func(id, run int64, conclusion string) {
		if err := st.UpsertCIJob(ctx, model.CIJob{ID: id, RunID: run, Repo: "me/app", Name: "test", Workflow: "Build", Branch: "main",
			Labels: []string{}, Status: "completed", Conclusion: conclusion, QueuedAt: at}); err != nil {
			t.Fatal(err)
		}
	}
	job(1, 10, "failure")
	check("Build failed in me/app") // CI was already being watched
	job(2, 10, "failure")
	check()
	job(3, 11, "success")
	job(4, 12, "failure")
	job(5, 12, "failure")
	check("Build failed in me/app")
	check()
}

func TestOutageIsReportedAfterTheStart(t *testing.T) {
	_, _, _, st := newTestServer(t)
	ctx, srv := context.Background(), testServer
	now := time.Now()
	last := func() string {
		list, err := st.Notifications(ctx, 1)
		if err != nil {
			t.Fatal(err)
		}
		if len(list) == 0 {
			return ""
		}
		return list[0].Title
	}
	srv.reportOutage(ctx, now) // the very first start
	srv.reportOutage(ctx, now.Add(5*time.Minute))
	if last() != "" {
		t.Fatalf("a restart is no outage: %q", last())
	}
	srv.reportOutage(ctx, now.Add(3*time.Hour))
	if last() != "The Orbit server is back" {
		t.Fatalf("got %q", last())
	}
}

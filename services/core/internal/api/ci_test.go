package api

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeGitHub is the part of the REST API scheduling uses.
type fakeGitHub struct {
	mu      sync.Mutex
	private bool
	status  string // of the one job
	runner  string
	created []string
	deleted int
	id      int // of the one job, 7 by default
}

func (g *fakeGitHub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if r.Header.Get("Authorization") != "Bearer gh-token" {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	path := strings.TrimPrefix(r.URL.Path, "/repos/me/app")
	id := g.id
	if id == 0 {
		id = 7
	}
	job := map[string]any{"id": id, "run_id": 1, "name": "build", "workflow_name": "CI", "head_branch": "main",
		"labels": []string{"self-hosted", "orbit", "orbit-m"}, "status": g.status, "runner_name": g.runner}
	if g.status == "completed" {
		job["conclusion"] = "success"
	}
	switch {
	case path == "":
		_ = json.NewEncoder(w).Encode(map[string]any{"private": g.private})
	case path == "/actions/runs":
		runs := []map[string]any{}
		if g.status != "completed" && r.URL.Query().Get("status") == "queued" {
			runs = append(runs, map[string]any{"id": 1})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"workflow_runs": runs})
	case path == "/actions/runs/1/jobs":
		_ = json.NewEncoder(w).Encode(map[string]any{"jobs": []any{job}})
	case path == fmt.Sprintf("/actions/jobs/%d", id):
		_ = json.NewEncoder(w).Encode(job)
	case path == "/actions/runners/generate-jitconfig":
		var in struct {
			Name string `json:"name"`
		}
		_ = json.NewDecoder(r.Body).Decode(&in)
		g.created = append(g.created, in.Name)
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(map[string]any{"runner": map[string]any{"id": 99}, "encoded_jit_config": "c2VjcmV0"})
	case r.Method == http.MethodDelete:
		g.deleted++
		w.WriteHeader(http.StatusNoContent)
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

func (g *fakeGitHub) set(status, runner string) {
	g.mu.Lock()
	g.status, g.runner = status, runner
	g.mu.Unlock()
}

func putJSON(t *testing.T, client *http.Client, url string, body any) int {
	t.Helper()
	b, _ := json.Marshal(body)
	req, _ := http.NewRequest(http.MethodPut, url, strings.NewReader(string(b)))
	req.Header.Set("Content-Type", "application/json")
	res, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	return res.StatusCode
}

func (a testAgent) next(t *testing.T, typ string) map[string]any {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	for {
		_, data, err := a.conn.Read(ctx)
		if err != nil {
			t.Fatalf("waiting for %s: %v", typ, err)
		}
		var env struct {
			Type    string         `json:"type"`
			Payload map[string]any `json:"payload"`
		}
		if json.Unmarshal(data, &env) == nil && env.Type == typ {
			return env.Payload
		}
	}
}

func ciGet(t *testing.T, client *http.Client, url string) (string, map[string]any) {
	t.Helper()
	res, err := client.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(res.Body)
	var out map[string]any
	_ = json.Unmarshal(raw, &out)
	return string(raw), out
}

func TestCIFromQueueToDone(t *testing.T) {
	ts, client, _, st := newTestServer(t)
	loginAsOwner(t, ts, client)
	gh := &fakeGitHub{private: false, status: "queued"}
	hubSrv := httptest.NewServer(gh)
	t.Cleanup(hubSrv.Close)
	testServer.ci.API, testServer.cfg.GitHubAPI = hubSrv.URL, hubSrv.URL
	testServer.ci.Grace = time.Millisecond

	settings := map[string]any{"repo": "me/app", "token": "gh-token", "enabled": true, "suspend_minutes": 10, "password": "a-very-strong-password-123"}
	if code := putJSON(t, client, ts.URL+"/api/v1/ci/settings", settings); code != http.StatusUnprocessableEntity {
		t.Fatalf("a public repository must be refused, got %d", code)
	}
	gh.private = true
	wrong := map[string]any{"repo": "me/app", "token": "gh-token", "enabled": true, "password": "nope"}
	if code := putJSON(t, client, ts.URL+"/api/v1/ci/settings", wrong); code != http.StatusForbidden {
		t.Fatalf("wrong password: %d", code)
	}
	if code := putJSON(t, client, ts.URL+"/api/v1/ci/settings", settings); code != http.StatusNoContent {
		t.Fatalf("settings: %d", code)
	}

	ciCaps := map[string]any{"arch": "x64", "cpus": 8, "memory_mb": 16384, "max_jobs": 1, "running": []string{}, "runtime": "podman"}
	caps := map[string]any{"actions": []string{"ping_agent"}, "ci": ciCaps}
	box := enrollAndConnect(t, ts, client, "builder", caps)
	beat := func(running ...string) {
		ciCaps["running"] = append([]string{}, running...)
		box.send(t, "heartbeat", "", map[string]any{"agent_version": "0.7.0", "os": "linux", "arch": "amd64",
			"capabilities": caps, "cpu_usage_percent": 5, "memory_total_bytes": int64(32 << 30), "memory_used_bytes": int64(4 << 30)})
	}
	beat()

	testServer.ci.Tick(context.Background())
	run := box.next(t, "ci_run")
	name, _ := run["name"].(string)
	if run["jit_config"] != "c2VjcmV0" || run["cpus"] != float64(4) || run["memory_mb"] != float64(8192) || !slices.Contains(gh.created, name) {
		t.Fatalf("ci_run: %v", run)
	}
	// A second tick must not start a second runner for the same job.
	beat(name)
	testServer.ci.Tick(context.Background())
	if len(gh.created) != 1 {
		t.Fatalf("runners: %v", gh.created)
	}

	box.send(t, "ci_status", "", map[string]any{"name": name, "state": "running"})
	box.send(t, "ci_log", "", map[string]any{"name": name, "lines": []string{"compiling", "done"}})
	gh.set("in_progress", name)
	testServer.ci.Tick(context.Background())

	raw, _ := ciGet(t, client, ts.URL+"/api/v1/ci/runners/"+name+"/log")
	if !strings.Contains(raw, "compiling") || !strings.Contains(raw, `"running"`) {
		t.Fatalf("log: %s", raw)
	}
	overview, _ := ciGet(t, client, ts.URL+"/api/v1/ci")
	if strings.Contains(overview, "gh-token") || strings.Contains(overview, "c2VjcmV0") {
		t.Fatalf("the overview leaks a secret: %s", overview)
	}

	// A runner Orbit does not know is told to stop.
	beat(name, "orbit-ffffffffffff")
	if c := box.next(t, "ci_cancel"); c["name"] != "orbit-ffffffffffff" {
		t.Fatalf("cancel: %v", c)
	}

	box.send(t, "ci_status", "", map[string]any{"name": name, "state": "exited"})
	beat()
	gh.set("completed", name)
	testServer.ci.Tick(context.Background())
	_, out := ciGet(t, client, ts.URL+"/api/v1/ci")
	job := out["jobs"].([]any)[0].(map[string]any)
	runner := out["runners"].([]any)[0].(map[string]any)
	if job["status"] != "completed" || job["conclusion"] != "success" || runner["status"] != "done" {
		t.Fatalf("job %v runner %v", job, runner)
	}
	if _, err := st.CIRunner(context.Background(), name); err != nil {
		t.Fatal(err)
	}
}

// A repository that turns public must not get another runner.
func TestCIStopsWhenTheRepositoryTurnsPublic(t *testing.T) {
	ts, client, _, _ := newTestServer(t)
	loginAsOwner(t, ts, client)
	gh := &fakeGitHub{private: true, status: "queued"}
	hubSrv := httptest.NewServer(gh)
	t.Cleanup(hubSrv.Close)
	testServer.ci.API, testServer.cfg.GitHubAPI = hubSrv.URL, hubSrv.URL
	if code := putJSON(t, client, ts.URL+"/api/v1/ci/settings", map[string]any{"repo": "me/app", "token": "gh-token",
		"enabled": true, "password": "a-very-strong-password-123"}); code != http.StatusNoContent {
		t.Fatalf("settings: %d", code)
	}
	enrollAndConnect(t, ts, client, "builder", map[string]any{"ci": map[string]any{
		"arch": "x64", "cpus": 8, "memory_mb": 16384, "max_jobs": 1, "running": []string{}}})
	gh.mu.Lock()
	gh.private = false
	gh.mu.Unlock()
	testServer.ci.Tick(context.Background())
	overview, _ := ciGet(t, client, ts.URL+"/api/v1/ci")
	if len(gh.created) != 0 || !strings.Contains(overview, "repository is public") {
		t.Fatalf("runners %v: %s", gh.created, overview)
	}
}

func TestCIWakesASleepingDevice(t *testing.T) {
	ts, client, wolFake, _ := newTestServer(t)
	loginAsOwner(t, ts, client)
	gh := &fakeGitHub{private: true, status: "queued"}
	hubSrv := httptest.NewServer(gh)
	t.Cleanup(hubSrv.Close)
	testServer.ci.API, testServer.cfg.GitHubAPI = hubSrv.URL, hubSrv.URL
	if code := putJSON(t, client, ts.URL+"/api/v1/ci/settings", map[string]any{"repo": "me/app", "token": "gh-token",
		"enabled": true, "password": "a-very-strong-password-123"}); code != http.StatusNoContent {
		t.Fatalf("settings: %d", code)
	}
	box := enrollAndConnect(t, ts, client, "desktop", map[string]any{"ci": map[string]any{
		"arch": "x64", "cpus": 8, "memory_mb": 16384, "max_jobs": 1, "running": []string{}}})
	req, _ := http.NewRequest(http.MethodPatch, ts.URL+"/api/v1/devices/"+box.deviceID, strings.NewReader(`{"mac_address":"aa:bb:cc:dd:ee:ff"}`))
	req.Header.Set("Content-Type", "application/json")
	res, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("set MAC: %d", res.StatusCode)
	}
	box.conn.CloseNow()
	for i := 0; testServer.hub.IsAgentConnected(box.deviceID) && i < 100; i++ {
		time.Sleep(20 * time.Millisecond)
	}
	testServer.ci.Tick(context.Background())
	testServer.ci.Tick(context.Background()) // one wake, not one per tick
	if wolFake.calls != 1 || len(gh.created) != 0 {
		t.Fatalf("wakes %d, runners %v", wolFake.calls, gh.created)
	}
	overview, _ := ciGet(t, client, ts.URL+"/api/v1/ci")
	if !strings.Contains(overview, "waking desktop") {
		t.Fatalf("no note: %s", overview)
	}
}

// manyRepos serves several repositories, each with its own fakeGitHub.
type manyRepos map[string]*fakeGitHub

func (m manyRepos) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	for name, g := range m {
		if rest, ok := strings.CutPrefix(r.URL.Path, "/repos/"+name); ok {
			r.URL.Path = "/repos/me/app" + rest
			g.ServeHTTP(w, r)
			return
		}
	}
	w.WriteHeader(http.StatusNotFound)
}

func TestCIServesSeveralRepositories(t *testing.T) {
	ts, client, _, _ := newTestServer(t)
	loginAsOwner(t, ts, client)
	one := &fakeGitHub{private: true, status: "queued", id: 7}
	two := &fakeGitHub{private: true, status: "queued", id: 8}
	broken := &fakeGitHub{private: true, status: "queued", id: 9}
	hubSrv := httptest.NewServer(manyRepos{"me/one": one, "me/two": two, "me/broken": broken})
	t.Cleanup(hubSrv.Close)
	testServer.ci.API, testServer.cfg.GitHubAPI = hubSrv.URL, hubSrv.URL

	save := func(token string, repos ...string) int {
		return putJSON(t, client, ts.URL+"/api/v1/ci/settings", map[string]any{"repos": repos, "token": token,
			"enabled": true, "password": "a-very-strong-password-123"})
	}
	two.private = false
	if code := save("gh-token", "me/one", "me/two"); code != http.StatusUnprocessableEntity {
		t.Fatalf("one public repository must refuse the list, got %d", code)
	}
	two.private = true
	if code := save("gh-token", "me/one", "not a repo"); code != http.StatusBadRequest {
		t.Fatalf("malformed name: %d", code)
	}
	if code := save("gh-token", "me/one"); code != http.StatusNoContent {
		t.Fatalf("settings: %d", code)
	}
	if code := save("", "me/two"); code != http.StatusBadRequest {
		t.Fatalf("the token must not move to other repositories, got %d", code)
	}
	if code := save("", "me/one", "me/two", "ME/Two", "me/broken"); code != http.StatusNoContent {
		t.Fatalf("adding repositories: %d", code)
	}
	if got := testServer.ci.Settings().Repos; !slices.Equal(got, []string{"me/one", "me/two", "me/broken"}) {
		t.Fatalf("repos: %v", got)
	}

	ciCaps := map[string]any{"arch": "x64", "cpus": 8, "memory_mb": 16384, "max_jobs": 4, "running": []string{}}
	box := enrollAndConnect(t, ts, client, "builder", map[string]any{"ci": ciCaps})
	broken.mu.Lock()
	broken.private = false
	broken.mu.Unlock()

	// The jobs carry the same labels, and still each repository gets its own
	// runner. The third one only reports its problem.
	testServer.ci.Tick(context.Background())
	box.next(t, "ci_run")
	box.next(t, "ci_run")
	testServer.ci.Tick(context.Background())
	if len(one.created) != 1 || len(two.created) != 1 || len(broken.created) != 0 {
		t.Fatalf("runners: %v %v %v", one.created, two.created, broken.created)
	}
	_, out := ciGet(t, client, ts.URL+"/api/v1/ci")
	errs := out["repo_errors"].(map[string]any)
	if len(errs) != 1 || !strings.Contains(errs["me/broken"].(string), "public") {
		t.Fatalf("errors: %v", errs)
	}

	// Turning public also withdraws a runner that has no job yet.
	two.mu.Lock()
	two.private = false
	two.mu.Unlock()
	testServer.ci.Recheck = time.Nanosecond
	testServer.ci.Tick(context.Background())
	if c := box.next(t, "ci_cancel"); c["name"] != two.created[0] || two.deleted != 1 || one.deleted != 0 {
		t.Fatalf("cancel %v, deleted %d and %d", c, one.deleted, two.deleted)
	}

	// Disconnecting drops the job of that repository only.
	if code := save("", "me/one"); code != http.StatusNoContent {
		t.Fatalf("removing: %d", code)
	}
	testServer.ci.Tick(context.Background())
	_, out = ciGet(t, client, ts.URL+"/api/v1/ci")
	for _, v := range out["jobs"].([]any) {
		j := v.(map[string]any)
		if want := map[bool]string{true: "queued", false: "completed"}[j["repo"] == "me/one"]; j["status"] != want {
			t.Fatalf("job: %v", j)
		}
	}
}

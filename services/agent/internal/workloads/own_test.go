package workloads

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// notes is an application with a database, neither of which Orbit ships.
func notes() Workload {
	digest := "@sha256:" + strings.Repeat("7", 64)
	return Workload{ID: "wl_aaaaaaaaaaaa", Name: "Notes", Revision: 1, Wanted: Running, Containers: []Container{
		{Name: "db", Image: "docker.io/library/postgres" + digest, User: 999, Writable: true, MemoryMB: 512, CPUs: 1, PIDs: 200, StopSeconds: 60,
			Secrets: []SecretRef{{"POSTGRES_PASSWORD", "dbpass"}}, Volumes: []Volume{{"db", "/var/lib/postgresql"}},
			Health: Health{Command: []string{"pg_isready"}, IntervalSeconds: 10, StartSeconds: 60}},
		{Name: "app", Image: "ghcr.io/example/notes" + digest, MemoryMB: 256, CPUs: 1, PIDs: 100, StopSeconds: 10,
			Args: []string{"--title", "My notes"}, Secrets: []SecretRef{{"DB_PASSWORD", "dbpass"}}, Ports: []Port{{Container: 80, Host: PortMin}}},
	}}
}

func TestQuadletForSeveralContainers(t *testing.T) {
	files, err := Files(notes())
	if err != nil {
		t.Fatal(err)
	}
	db, app := files["orbit-wl_aaaaaaaaaaaa-app-db.container"], files["orbit-wl_aaaaaaaaaaaa-app-app.container"]
	for _, line := range []string{"ReadOnly=false", "User=999", "Notify=healthy", "Secret=orbit-wl_aaaaaaaaaaaa-secret-dbpass,type=env,target=POSTGRES_PASSWORD"} {
		if !strings.Contains(db, line+"\n") {
			t.Errorf("the database lacks %q", line)
		}
	}
	for _, line := range []string{"After=orbit-wl_aaaaaaaaaaaa-app-db.service", `Exec="--title" "My notes"`, "Sysctl=net.ipv4.ip_unprivileged_port_start=0",
		"ReadOnly=true", "Tmpfs=/run:rw,nosuid,nodev,mode=1777", "DropCapability=all", "NoNewPrivileges=true", "NetworkAlias=app"} {
		if !strings.Contains(app, line+"\n") {
			t.Errorf("the application lacks %q", line)
		}
	}
	for _, part := range []string{"User=", "Health", "Notify"} {
		if strings.Contains(app, part) {
			t.Errorf("the application has %q", part)
		}
	}
	if strings.Contains(db, "After=") {
		t.Error("the first container waits for another")
	}
}

func passwd(text string) string {
	var b bytes.Buffer
	w := tar.NewWriter(&b)
	_ = w.WriteHeader(&tar.Header{Name: "passwd", Size: int64(len(text)), Mode: 0o644})
	_, _ = w.Write([]byte(text))
	_ = w.Close()
	return b.String()
}

func TestImagesThatRunAsRootAreRefused(t *testing.T) {
	for _, c := range []struct {
		user, list string
		ok         bool
	}{
		{"", "", false}, {"root", "", false}, {"0:1000", "", false}, {"00", "", false}, {"101", "", true}, {"101:0", "", true},
		{"app", "root:x:0:0::/:\napp:x:1001:1001::/:\n", true},
		{"app", "root:x:0:0::/:\napp:x:0:0::/:\n", false}, // root under another name
		{"app", "root:x:0:0::/:\n", false},
	} {
		m := &machine{answer: func(line string) (string, error) {
			switch {
			case strings.Contains(line, "image inspect"):
				return c.user, nil
			case strings.Contains(line, "podman cp"):
				return passwd(c.list), nil
			case strings.Contains(line, "LoadState"):
				return "loaded", nil
			}
			return "", nil
		}}
		p := &podman{dir: t.TempDir(), run: m.run}
		err := p.Start(context.Background(), notes(), func(string) {})
		if (err == nil) != c.ok || m.called("restart") != c.ok {
			t.Errorf("user %q in %q: %v", c.user, c.list, err)
		}
	}
}

func TestRootNeedsToBeAskedFor(t *testing.T) {
	w := notes()
	w.Containers[1].Root = true
	m := &machine{answer: func(line string) (string, error) {
		if strings.Contains(line, "LoadState") {
			return "loaded", nil
		}
		return "", nil // the image names no user, so it is root
	}}
	p := &podman{dir: t.TempDir(), run: m.run}
	if err := p.Start(context.Background(), w, func(string) {}); err != nil || !m.called("restart") {
		t.Fatal("refused although it is allowed:", err)
	}
	files, err := Files(w)
	if err != nil {
		t.Fatal(err)
	}
	app := files["orbit-wl_aaaaaaaaaaaa-app-app.container"]
	for _, line := range []string{"User=0", "Group=0", "DropCapability=all", "AddCapability=CHOWN DAC_OVERRIDE FOWNER KILL SETGID SETUID", "NoNewPrivileges=true", "Tmpfs=/run:rw,exec,nosuid,nodev,mode=755"} {
		if !strings.Contains(app, line+"\n") {
			t.Errorf("the application lacks %q", line)
		}
	}
	if strings.Contains(files["orbit-wl_aaaaaaaaaaaa-app-db.container"], "AddCapability") {
		t.Error("the other container got capabilities too")
	}
	shipped := sample()
	if shipped.Own() {
		t.Error("a template needs the owner's permission")
	}
	if shipped.Containers[0].User, shipped.Containers[0].Root = 0, true; !shipped.Own() {
		t.Error("a shipped image as root does not need the owner's permission")
	}
}

func TestSecretsStayOutOfArgumentsAndFiles(t *testing.T) {
	const value = "pass word\n$%\""
	ctx, w := context.Background(), notes()
	stored := map[string]string{}
	m := &machine{}
	m.answer = func(line string) (string, error) {
		switch {
		case strings.Contains(line, "secret exists") && len(stored) == 0:
			return "", errors.New("no")
		case strings.Contains(line, "image inspect"):
			return "101", nil
		case strings.Contains(line, "secret ls"):
			return "orbit-wl_aaaaaaaaaaaa-secret-dbpass", nil
		case strings.Contains(line, "LoadState"):
			return "loaded", nil
		}
		return "", nil
	}
	p := &podman{dir: t.TempDir(), run: m.run}
	p.feed = func(ctx context.Context, limit time.Duration, stdin, program string, args ...string) (string, error) {
		stored[args[len(args)-2]] = stdin
		return m.run(ctx, limit, program, args...)
	}
	if err := p.Start(ctx, w, func(string) {}); err == nil || m.called("pull") {
		t.Fatal("started without its secret:", err)
	}
	for _, bad := range []struct{ id, name, value string }{{"../x", "dbpass", "x"}, {w.ID, "--driver", "x"}, {w.ID, "dbpass", ""}, {w.ID, "dbpass", "a\x00b"}} {
		if p.Secrets(ctx, bad.id, map[string]string{bad.name: bad.value}) == nil {
			t.Errorf("stored %+v", bad)
		}
	}
	if err := p.Secrets(ctx, w.ID, map[string]string{"dbpass": value}); err != nil || stored["orbit-wl_aaaaaaaaaaaa-secret-dbpass"] != value {
		t.Fatal(err, stored)
	}
	if err := p.Start(ctx, w, func(string) {}); err != nil {
		t.Fatal(err)
	}
	if m.called("pass word") {
		t.Fatal("the value is in an argument")
	}
	paths, _ := filepath.Glob(filepath.Join(p.dir, "*"))
	for _, path := range paths {
		if raw, _ := os.ReadFile(path); strings.Contains(string(raw), "pass word") {
			t.Fatal("the value is in", path)
		}
	}
	// An edit starts everything again, also when only a value changed, and ends
	// containers that are no longer part of it.
	m.forget()
	w.Revision, w.Edited = 2, 2
	db := w.Containers[0]
	w.Containers = w.Containers[1:]
	if err := p.Start(ctx, w, func(string) {}); err != nil || !m.called("stop orbit-wl_aaaaaaaaaaaa-app-db.service") || !m.called("restart --no-block orbit-wl_aaaaaaaaaaaa-app-app.service") {
		t.Fatal(err, m.calls)
	}
	w.Containers = append([]Container{db}, w.Containers...)
	// Kept data needs its password, deleted data does not.
	w.Wanted = Removed
	if err := p.Remove(ctx, w); err != nil || m.called("secret rm") {
		t.Fatal(err)
	}
	w.DeleteData = true
	if err := p.Remove(ctx, w); err != nil || !m.called("secret rm orbit-wl_aaaaaaaaaaaa-secret-dbpass") {
		t.Fatal(err)
	}
}

func TestOwnImagesNeedTheOwner(t *testing.T) {
	e := &fakeEngine{memory: 8192, state: map[string]string{}}
	b := newManagerBench(t, e, filepath.Join(t.TempDir(), "w.json"))
	allow := func(yes bool) { e.mu.Lock(); e.own = yes; e.mu.Unlock(); b.later(time.Hour) }
	w := notes()
	_ = b.Set([]Workload{w})
	if got := b.wait("failed"); !strings.Contains(got.Message, "come with Orbit") || e.count() != 0 {
		t.Fatal(got, e.count())
	}
	if _, err := b.Image(context.Background(), "nginx"); err == nil {
		t.Fatal("asked a registry without permission")
	}
	allow(true)
	b.wait("running")
	allow(false)
	b.wait("failed")
	if st, _ := e.State(context.Background(), w); st.State != "stopped" {
		t.Fatal("it still runs after the permission was taken back")
	}
	allow(true)
	b.wait("running")
	// What Orbit ships needs no permission.
	allow(false)
	_ = b.Set([]Workload{sample()})
	b.wait("running")
}

func TestPresentLimit(t *testing.T) {
	if got := presentLimit(sliceLimits(3000, nil)); got != 3000 {
		t.Fatal(got)
	}
	if got := presentLimit(""); got != 0 {
		t.Fatal(got)
	}
}

func TestSplitImage(t *testing.T) {
	digest := "sha256:" + strings.Repeat("a", 64)
	for in, want := range map[string]string{
		"nginx": "docker.io library/nginx latest", " postgres:17 ": "docker.io library/postgres 17",
		"grafana/grafana:12": "docker.io grafana/grafana 12", "ghcr.io/a/b/c:v1": "ghcr.io a/b/c v1",
		"registry.example.com:5000/x": "registry.example.com:5000 x latest", "nginx:1@" + digest: "docker.io library/nginx " + digest,
		"docker://quay.io/a/b": "quay.io a/b latest",
		"":                     "", "localhost/x": "", "localhost:5000/x": "", "127.0.0.1:8080/x": "", "Nginx": "", "a/../b": "", "nginx:a b": "",
		"nginx@sha256:1": "", "nginx:": "", "https://example.com/x": "", "x?y": "", "user@example.com/x": "",
	} {
		host, repo, ref, err := splitImage(in)
		if got := strings.TrimSpace(host + " " + repo + " " + ref); got != want || (err == nil) != (want != "") {
			t.Errorf("%q: %q %v, want %q", in, got, err, want)
		}
	}
}

// fakeRegistry behaves like Docker Hub: a token for everybody, one index for
// several processors.
func fakeRegistry(t *testing.T) (r *registry, server *httptest.Server, docs map[string]string) {
	docs = map[string]string{}
	add := func(kind, text string) string {
		d := fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(text)))
		docs["/v2/a/b/"+kind+"/"+d] = text
		return d
	}
	config := add("blobs", `{"architecture":"arm64","config":{"User":"grafana:0","ExposedPorts":{"3000/tcp":{},"53/udp":{},"80":{}},"Volumes":{"/data/":{},"/a b":{}},"Healthcheck":{"Test":["CMD-SHELL","curl -f http://localhost:3000/ || exit 1"]}}}`)
	one := add("manifests", `{"config":{"digest":"`+config+`"},"layers":[{"size":3145728},{"size":2097152}]}`)
	docs["/v2/a/b/manifests/latest"] = `{"manifests":[{"digest":"sha256:0","platform":{"os":"linux","architecture":"amd64"}},{"digest":"` + one + `","platform":{"os":"linux","architecture":"arm64"}}]}`
	server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		if q.URL.Path == "/token" {
			if user, pass, given := q.BasicAuth(); given && (user != "ann" || pass != "s3cret:x") {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			_, _ = fmt.Fprintf(w, `{"token":"t-%s"}`, q.URL.Query().Get("scope"))
			return
		}
		if q.Header.Get("Authorization") != "Bearer t-pull" {
			w.Header().Set("WWW-Authenticate", `Bearer realm="https://`+q.Host+`/token",service="s",scope="pull"`)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if q.URL.Path == "/v2/" {
			return
		}
		text, ok := docs[q.URL.Path]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
		}
		_, _ = w.Write([]byte(text))
	}))
	t.Cleanup(server.Close)
	client := server.Client()
	transport := client.Transport.(*http.Transport)
	transport.TLSClientConfig.ServerName = "example.com"
	address := server.Listener.Addr().String()
	transport.DialContext = dialTo(address)
	return &registry{client: client, arch: "arm64"}, server, docs
}

func dialTo(address string) func(context.Context, string, string) (net.Conn, error) {
	return func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, address)
	}
}

func TestLookAtAnImage(t *testing.T) {
	ctx := context.Background()
	r, _, docs := fakeRegistry(t)
	info, err := r.Look(ctx, "example.com/a/b")
	if err != nil {
		t.Fatal(err)
	}
	want := fmt.Sprintf("example.com/a/b@sha256:%x", sha256.Sum256([]byte(docs["/v2/a/b/manifests/latest"])))
	if info.Image != want || info.User != "grafana:0" || info.Root || !slices.Equal(info.Ports, []int{80, 3000}) || !slices.Equal(info.UDPPorts, []int{53}) || info.Tag != "latest" || !slices.Equal(info.Volumes, []string{"/data"}) ||
		!slices.Equal(info.Health, []string{"curl", "-f", "http://localhost:3000/"}) || info.DownloadMB != 5 {
		t.Fatalf("%+v", info)
	}
	if _, err := r.Look(ctx, "example.com/a/c"); err == nil || !strings.Contains(err.Error(), "private") {
		t.Fatal(err)
	}
	r.arch = "riscv64"
	if _, err := r.Look(ctx, "example.com/a/b"); err == nil || !strings.Contains(err.Error(), "this device") {
		t.Fatal(err)
	}
	r.arch = "arm64"
	for path := range docs {
		if strings.Contains(path, "/blobs/") {
			docs[path] = `{"architecture":"arm64"}`
		}
	}
	if _, err := r.Look(ctx, "example.com/a/b"); err == nil {
		t.Fatal("believed a document that does not match its digest")
	}
}

func TestRegistryIsNeverThisDevice(t *testing.T) {
	_, server, _ := fakeRegistry(t)
	r := newRegistry()
	if _, err := r.get(context.Background(), server.URL+"/v2/a/b/manifests/latest", "latest", &struct{}{}); err == nil || !strings.Contains(err.Error(), "reached") {
		t.Fatal(err)
	}
}

func TestSimpleCheck(t *testing.T) {
	for _, c := range []struct {
		test []string
		want string
	}{
		{nil, ""}, {[]string{"NONE"}, ""}, {[]string{"CMD", "redis-cli", "ping"}, "redis-cli ping"},
		{[]string{"CMD-SHELL", "pg_isready -U app || exit 1"}, "pg_isready -U app"},
		{[]string{"CMD-SHELL", "a | b"}, ""}, {[]string{"CMD-SHELL", "echo $X"}, ""}, {[]string{"CMD", "sh", "-c", "a; b"}, ""},
	} {
		if got := strings.Join(simpleCheck(c.test), " "); got != c.want {
			t.Errorf("%q: %q", c.test, got)
		}
	}
}

// TestRealRegistry asks Docker Hub. It runs only when asked for.
func TestRealRegistry(t *testing.T) {
	names := os.Getenv("ORBIT_TEST_IMAGES")
	if names == "" {
		t.Skip("ORBIT_TEST_IMAGES is not set")
	}
	for _, name := range strings.Fields(names) {
		info, err := newRegistry().Look(context.Background(), name)
		t.Logf("%s: %+v %v", name, info, err)
	}
}

// The images of the templates can run anything, given the right settings.
func TestOtherUseOfAShippedImageNeedsPermission(t *testing.T) {
	for name, change := range map[string]func(*Container){
		"another setting":      func(c *Container) { c.Env = map[string]string{"CUSTOM_SERVER": "x"} },
		"options in a value":   func(c *Container) { c.Env = map[string]string{"MEMORY": "1G -javaagent:x"} },
		"an address":           func(c *Container) { c.Env = map[string]string{"TYPE": "https://example.com/x"} },
		"a secret":             func(c *Container) { c.Secrets = []SecretRef{{Env: "OPS", Name: "ops"}} },
		"arguments":            func(c *Container) { c.Args = []string{"sh"} },
		"another check":        func(c *Container) { c.Health.Command = []string{"sh", "-c", "x"} },
		"a similar image name": func(c *Container) { c.Image = strings.Replace(c.Image, "itzg/", "itzg2/", 1) },
	} {
		w := sample()
		if change(&w.Containers[0]); !w.Own() {
			t.Errorf("%s does not need the owner's permission", name)
		}
	}
}

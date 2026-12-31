// Command orbit is the command line for an Orbit server: look at devices, wake
// them, run actions and workflows, and forward a port from a device.
package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/coder/websocket"
	"golang.org/x/term"
)

const usage = `orbit – command line for your Orbit server

  orbit login --server https://host.ts.net [--email you@example.com]
  orbit login --server https://host.ts.net --token        (API token, read from stdin)
  orbit logout

  orbit devices                       list devices
  orbit wake <device>                 wake it, or turn its screen on if it already runs
  orbit ping <device>
  orbit sleep|lock|restart|shutdown <device> [--yes]
  orbit app start|stop|restart <device> <app> [--yes]
  orbit workflows                     list workflows and sessions
  orbit run <workflow> [--yes]        start one and follow it
  orbit jobs                          recent runs
  orbit forward <device> <port> [--local PORT]
                                      reach a port of a device on this computer
                                      (needs a password login, not a token)

<device>, <app> and <workflow> accept a name or an id. ORBIT_URL and ORBIT_TOKEN
override the saved login.`

const sessionCookie = "ch_session"

type config struct {
	Server  string `json:"server"`
	Token   string `json:"token,omitempty"`
	Session string `json:"session,omitempty"`
}

type device struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Status   string `json:"status"`
	OS       string `json:"os"`
	Version  string `json:"agent_version"`
	Services []struct {
		ID   string `json:"id"`
		Apps []struct {
			ID    string `json:"id"`
			Name  string `json:"name"`
			State string `json:"state"`
		} `json:"apps"`
	} `json:"services"`
}

type workflow struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Confirm bool   `json:"requires_confirm"`
	Steps   []any  `json:"steps"`
}

type job struct {
	ID       string    `json:"id"`
	Name     string    `json:"workflow_name"`
	Title    string    `json:"title"`
	Status   string    `json:"status"`
	Error    string    `json:"error_message"`
	Created  time.Time `json:"created_at"`
	Progress []struct {
		Label   string `json:"label"`
		Status  string `json:"status"`
		Message string `json:"message"`
	} `json:"steps"`
}

func configPath() (string, error) {
	if p := os.Getenv("ORBIT_CONFIG"); p != "" {
		return p, nil
	}
	dir, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, ".config", "orbit", "cli.json"), nil
}

func load() (config, error) {
	var c config
	path, err := configPath()
	if err != nil {
		return c, err
	}
	if b, err := os.ReadFile(path); err == nil {
		if err := json.Unmarshal(b, &c); err != nil {
			return c, fmt.Errorf("%s is damaged: %w", path, err)
		}
	}
	// A saved session or token never travels to a different server.
	if v := strings.TrimRight(os.Getenv("ORBIT_URL"), "/"); v != "" && v != c.Server {
		if v, err = checkServer(v); err != nil {
			return c, fmt.Errorf("ORBIT_URL: %w", err)
		}
		c = config{Server: v}
	}
	if v := os.Getenv("ORBIT_TOKEN"); v != "" {
		c.Token, c.Session = v, ""
	}
	return c, nil
}

func save(c config) error {
	path, err := configPath()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	b, _ := json.MarshalIndent(c, "", "  ")
	if err := os.WriteFile(path, b, 0o600); err != nil {
		return err
	}
	return os.Chmod(path, 0o600)
}

// checkServer refuses to send credentials in the clear to another machine.
func checkServer(raw string) (string, error) {
	u, err := url.Parse(strings.TrimRight(raw, "/"))
	if err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") {
		return "", errors.New("the server must look like https://host.example.ts.net")
	}
	if ip := net.ParseIP(u.Hostname()); u.Scheme == "http" && u.Hostname() != "localhost" && (ip == nil || !ip.IsLoopback()) {
		return "", errors.New("use https: http is only allowed for this computer")
	}
	return u.Scheme + "://" + u.Host, nil
}

func (c config) header() http.Header {
	h := http.Header{"Origin": {c.Server}}
	if c.Token != "" {
		h.Set("Authorization", "Bearer "+c.Token)
	}
	if c.Session != "" {
		h.Set("Cookie", sessionCookie+"="+c.Session)
	}
	return h
}

var httpClient = &http.Client{
	Timeout: 30 * time.Second,
	// Credentials must not follow a redirect to another host.
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

func (c config) do(ctx context.Context, method, path string, body, out any) (*http.Response, error) {
	if c.Server == "" {
		return nil, errors.New("not signed in: orbit login --server https://…")
	}
	var r io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		r = strings.NewReader(string(b))
	}
	req, err := http.NewRequestWithContext(ctx, method, c.Server+"/api/v1"+path, r)
	if err != nil {
		return nil, err
	}
	req.Header = c.header()
	req.Header.Set("Content-Type", "application/json")
	res, err := httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	b, err := io.ReadAll(io.LimitReader(res.Body, 16<<20))
	if err != nil {
		return res, err
	}
	if res.StatusCode >= 300 {
		var e struct {
			Error struct {
				Message string `json:"message"`
			} `json:"error"`
			Message string `json:"message"`
		}
		_ = json.Unmarshal(b, &e)
		msg := e.Error.Message
		if msg == "" {
			msg = e.Message
		}
		if msg == "" {
			msg = res.Status
		}
		return res, errors.New(msg)
	}
	if out != nil {
		return res, json.Unmarshal(b, out)
	}
	return res, nil
}

// pick finds one item by id or, ignoring case, by name.
func pick[T any](kind, want string, items []T, key func(T) (id, name string)) (T, error) {
	var zero T
	var found []T
	for _, it := range items {
		id, name := key(it)
		if id == want {
			return it, nil
		}
		if strings.EqualFold(name, want) {
			found = append(found, it)
		}
	}
	switch len(found) {
	case 1:
		return found[0], nil
	case 0:
		return zero, fmt.Errorf("no %s called %q", kind, want)
	}
	return zero, fmt.Errorf("several %ss are called %q, use the id", kind, want)
}

func (c config) devices(ctx context.Context) ([]device, error) {
	var out struct {
		Devices []device `json:"devices"`
	}
	_, err := c.do(ctx, http.MethodGet, "/devices", nil, &out)
	return out.Devices, err
}

func (c config) device(ctx context.Context, want string) (device, error) {
	all, err := c.devices(ctx)
	if err != nil {
		return device{}, err
	}
	return pick("device", want, all, func(d device) (string, string) { return d.ID, d.Name })
}

func (c config) action(ctx context.Context, d device, action string, params map[string]string, yes bool) error {
	body := map[string]any{"action_type": action, "confirm": yes}
	if params != nil {
		body["params"] = params
	}
	var out struct {
		Action struct {
			Status  string `json:"status"`
			Message string `json:"message"`
		} `json:"action"`
	}
	if _, err := c.do(ctx, http.MethodPost, "/devices/"+d.ID+"/actions", body, &out); err != nil {
		if !yes && strings.Contains(strings.ToLower(err.Error()), "confirm") {
			return fmt.Errorf("%w (add --yes)", err)
		}
		return err
	}
	fmt.Printf("%s: %s %s\n", d.Name, out.Action.Status, out.Action.Message)
	return nil
}

func table(rows [][]string) {
	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	for _, r := range rows {
		fmt.Fprintln(w, strings.Join(r, "\t"))
	}
	_ = w.Flush()
}

func login(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("login", flag.ExitOnError)
	server := fs.String("server", "", "Orbit server URL")
	email := fs.String("email", "", "account email")
	token := fs.Bool("token", false, "sign in with an API token read from stdin")
	_ = fs.Parse(args)
	base, err := checkServer(*server)
	if err != nil {
		return err
	}
	c := config{Server: base}
	in := bufio.NewReader(os.Stdin)
	secret := func(prompt string) (string, error) {
		fmt.Fprint(os.Stderr, prompt)
		if fd := int(os.Stdin.Fd()); term.IsTerminal(fd) {
			b, err := term.ReadPassword(fd)
			fmt.Fprintln(os.Stderr)
			return string(b), err
		}
		line, err := in.ReadString('\n')
		if err != nil && line == "" {
			return "", err
		}
		return strings.TrimRight(line, "\r\n"), nil
	}
	if *token {
		if c.Token, err = secret("API token: "); err != nil {
			return err
		}
		if _, err := c.devices(ctx); err != nil {
			return err
		}
	} else {
		if *email == "" {
			fmt.Fprint(os.Stderr, "Email: ")
			line, err := in.ReadString('\n')
			if err != nil {
				return err
			}
			*email = strings.TrimSpace(line)
		}
		password, err := secret("Password: ")
		if err != nil {
			return err
		}
		res, err := c.do(ctx, http.MethodPost, "/auth/login", map[string]string{"email": *email, "password": password}, nil)
		if err != nil {
			return err
		}
		for _, ck := range res.Cookies() {
			if ck.Name == sessionCookie {
				c.Session = ck.Value
			}
		}
		if c.Session == "" {
			return errors.New("the server did not start a session")
		}
	}
	if err := save(c); err != nil {
		return err
	}
	fmt.Println("Signed in to", base)
	return nil
}

func (c config) forward(ctx context.Context, d device, remote, local int) error {
	if c.Session == "" {
		return errors.New("forwarding needs a password login (orbit login), API tokens may not open tunnels")
	}
	l, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(local)))
	if err != nil {
		return err
	}
	defer l.Close()
	go func() { <-ctx.Done(); _ = l.Close() }()
	ws := "ws" + strings.TrimPrefix(c.Server, "http") + "/api/v1/devices/" + d.ID + "/forward/ws?port=" + strconv.Itoa(remote)
	fmt.Printf("%s → %s:%d  (Ctrl+C to stop)\n", l.Addr(), d.Name, remote)
	for {
		conn, err := l.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		go func() {
			defer conn.Close()
			sock, res, err := websocket.Dial(ctx, ws, &websocket.DialOptions{HTTPHeader: c.header()})
			if err != nil {
				status := ""
				if res != nil {
					status = " (" + res.Status + ")"
				}
				fmt.Fprintln(os.Stderr, "forward failed"+status+":", err)
				return
			}
			defer sock.CloseNow()
			sock.SetReadLimit(1 << 20)
			nc := websocket.NetConn(ctx, sock, websocket.MessageBinary)
			done := make(chan struct{}, 2)
			go func() { _, _ = io.Copy(nc, conn); done <- struct{}{} }()
			go func() { _, _ = io.Copy(conn, nc); done <- struct{}{} }()
			<-done
		}()
	}
}

func (c config) follow(ctx context.Context, id string) error {
	seen := map[int]string{}
	for {
		var out struct {
			Job job `json:"job"`
		}
		if _, err := c.do(ctx, http.MethodGet, "/jobs/"+id, nil, &out); err != nil {
			return err
		}
		for i, s := range out.Job.Progress {
			if s.Status != "pending" && seen[i] != s.Status {
				seen[i] = s.Status
				fmt.Printf("  %-9s %s %s\n", s.Status, s.Label, s.Message)
			}
		}
		switch out.Job.Status {
		case "succeeded":
			return nil
		case "failed", "cancelled":
			return fmt.Errorf("%s: %s", out.Job.Status, out.Job.Error)
		}
		select {
		case <-ctx.Done():
			fmt.Println("The job keeps running on the server. Cancel it on the Jobs page.")
			return nil
		case <-time.After(time.Second):
		}
	}
}

// split separates flags from positional arguments so flags may come last.
func split(args []string) (pos []string, yes bool, local int, err error) {
	for i := 0; i < len(args); i++ {
		switch a := args[i]; {
		case a == "--yes" || a == "-y":
			yes = true
		case a == "--local" && i+1 < len(args):
			i++
			if local, err = strconv.Atoi(args[i]); err != nil {
				return nil, false, 0, errors.New("--local needs a port number")
			}
		case strings.HasPrefix(a, "-"):
			return nil, false, 0, fmt.Errorf("unknown option %s", a)
		default:
			pos = append(pos, a)
		}
	}
	return pos, yes, local, nil
}

func run(ctx context.Context, args []string) error {
	if len(args) == 0 || args[0] == "help" || args[0] == "--help" || args[0] == "-h" {
		fmt.Println(usage)
		return nil
	}
	cmd := args[0]
	if cmd == "login" {
		return login(ctx, args[1:])
	}
	pos, yes, local, err := split(args[1:])
	if err != nil {
		return err
	}
	need := func(n int) error {
		if len(pos) != n {
			return errors.New("wrong number of arguments, see orbit help")
		}
		return nil
	}
	c, err := load()
	if err != nil {
		return err
	}
	switch cmd {
	case "logout":
		if c.Session != "" {
			_, _ = c.do(ctx, http.MethodPost, "/auth/logout", map[string]any{}, nil)
		}
		return save(config{Server: c.Server})
	case "devices":
		all, err := c.devices(ctx)
		if err != nil {
			return err
		}
		rows := [][]string{{"NAME", "STATUS", "OS", "AGENT", "ID"}}
		for _, d := range all {
			rows = append(rows, []string{d.Name, d.Status, d.OS, d.Version, d.ID})
		}
		table(rows)
		return nil
	case "wake", "ping", "sleep", "lock", "restart", "shutdown":
		if err := need(1); err != nil {
			return err
		}
		d, err := c.device(ctx, pos[0])
		if err != nil {
			return err
		}
		if cmd == "wake" && d.Status == "online" {
			return c.action(ctx, d, "wake_screen", nil, yes)
		}
		if cmd == "wake" {
			if _, err := c.do(ctx, http.MethodPost, "/devices/"+d.ID+"/wake", map[string]any{}, nil); err != nil {
				return err
			}
			fmt.Println("Wake request sent for", d.Name, "– it counts as awake only once its agent reconnects.")
			return nil
		}
		action := map[string]string{"ping": "ping_agent", "lock": "lock_screen"}[cmd]
		if action == "" {
			action = cmd
		}
		return c.action(ctx, d, action, nil, yes)
	case "app":
		if err := need(3); err != nil {
			return err
		}
		if pos[0] != "start" && pos[0] != "stop" && pos[0] != "restart" {
			return errors.New("use start, stop or restart")
		}
		d, err := c.device(ctx, pos[1])
		if err != nil {
			return err
		}
		type app struct{ id, name string }
		var apps []app
		for _, s := range d.Services {
			for _, a := range s.Apps {
				apps = append(apps, app{a.ID, a.Name})
			}
		}
		a, err := pick("app", pos[2], apps, func(a app) (string, string) { return a.id, a.name })
		if err != nil {
			return err
		}
		return c.action(ctx, d, "service_"+pos[0], map[string]string{"service": "app", "target": a.id}, yes)
	case "workflows", "run":
		var out struct {
			Workflows []workflow `json:"workflows"`
		}
		if _, err := c.do(ctx, http.MethodGet, "/workflows", nil, &out); err != nil {
			return err
		}
		if cmd == "workflows" {
			rows := [][]string{{"NAME", "STEPS", "ID"}}
			for _, w := range out.Workflows {
				rows = append(rows, []string{w.Name, strconv.Itoa(len(w.Steps)), w.ID})
			}
			table(rows)
			return nil
		}
		if err := need(1); err != nil {
			return err
		}
		w, err := pick("workflow", pos[0], out.Workflows, func(w workflow) (string, string) { return w.ID, w.Name })
		if err != nil {
			return err
		}
		if w.Confirm && !yes {
			return fmt.Errorf("%q needs confirmation, add --yes", w.Name)
		}
		var started struct {
			Job job `json:"job"`
		}
		if _, err := c.do(ctx, http.MethodPost, "/workflows/"+w.ID+"/run", map[string]any{"confirm": yes}, &started); err != nil {
			return err
		}
		fmt.Println("Started", w.Name)
		return c.follow(ctx, started.Job.ID)
	case "jobs":
		var out struct {
			Jobs []job `json:"jobs"`
		}
		if _, err := c.do(ctx, http.MethodGet, "/jobs?limit=20", nil, &out); err != nil {
			return err
		}
		rows := [][]string{{"STARTED", "STATUS", "NAME", "ID"}}
		for _, j := range out.Jobs {
			rows = append(rows, []string{j.Created.Local().Format("02.01. 15:04"), j.Status, j.Title, j.ID})
		}
		table(rows)
		return nil
	case "forward":
		if err := need(2); err != nil {
			return err
		}
		port, err := strconv.Atoi(pos[1])
		if err != nil || port < 1 || port > 65535 {
			return errors.New("the port must be a number between 1 and 65535")
		}
		d, err := c.device(ctx, pos[0])
		if err != nil {
			return err
		}
		if local == 0 {
			local = port
		}
		return c.forward(ctx, d, port, local)
	}
	return fmt.Errorf("unknown command %q, see orbit help", cmd)
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := run(ctx, os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "orbit:", err)
		os.Exit(1)
	}
}

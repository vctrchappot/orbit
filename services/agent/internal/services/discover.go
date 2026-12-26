package services

// Finds services without knowing them: the system says what it keeps running and
// which of it listens on a port. Read-only, and without special rights.

import (
	"cmp"
	"context"
	"html"
	"io"
	"net/http"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// StateFailed is a unit that ended with an error.
const StateFailed = "failed"

// Unit is a service that the system itself keeps running.
type Unit struct {
	ID    string `json:"id"` // what the system calls it, such as nginx.service
	Name  string `json:"name"`
	State string `json:"state"`
	// Main marks what a person cares about: installed by hand, reachable or
	// failed. The rest belongs to the operating system.
	Main        bool   `json:"main"`
	User        bool   `json:"user,omitempty"` // runs for the agent's own account
	Ports       []Port `json:"ports,omitempty"`
	MemoryBytes int64  `json:"memory_bytes,omitempty"`
	Since       string `json:"since,omitempty"`
}

// Port is a TCP port that a unit listens on.
type Port struct {
	Port  int    `json:"port"`
	Local bool   `json:"local,omitempty"` // only this device can reach it
	Web   bool   `json:"web,omitempty"`   // answers like a website
	Title string `json:"title,omitempty"` // of that website
}

const (
	maxUnits     = 80
	maxUnitPorts = 8
	webTries     = 3
)

// ownUnits belong to Orbit, whose state is shown elsewhere.
var ownUnits = regexp.MustCompile(`^((orbit-(core|web|gateway|helper|backup|update|runner-image)|compute-hub-agent)\.service|io\.computehub\..*|(?i:orbit-?helper))$`)

// systemUnits come with the operating system or have an adapter of their own, so
// a port does not make them interesting.
var systemUnits = regexp.MustCompile(`^(systemd-.*|ssh|sshd|tailscaled|chrony|chronyd|ntp|ntpsec|cups|cups-browsed|avahi-daemon|rpcbind|rpc-statd|dbus.*|docker|containerd|ollama|sunshine|NetworkManager|wpa_supplicant|ModemManager|snapd|exim4|multipathd|iscsid|xrdp.*|gnome-.*|libvirtd|virtlogd|dnsmasq|bluetooth)\.service$|^NetworkExtension\.|^(?i:tailscale|sshd|SunshineService|com\.docker\..*)$`)

// notWeb are ports of other protocols. Some programs log a wrong greeting as an attack.
var notWeb = []int{21, 22, 23, 25, 53, 88, 110, 111, 139, 143, 389, 445, 465, 587, 636, 853, 993, 995, 1433, 1521, 1883, 2049, 3306, 3389, 5432, 5672, 5900, 6379, 9042, 11211, 25565, 27017}

// parseUnits reads `systemctl show` for many units: blocks of KEY=value.
func parseUnits(out string, user bool) []Unit {
	units := []Unit{}
	for _, block := range strings.Split(strings.ReplaceAll(out, "\r", ""), "\n\n") {
		v := map[string]string{}
		for _, line := range strings.Split(block, "\n") {
			key, value, _ := strings.Cut(line, "=")
			v[key] = strings.TrimSpace(value)
		}
		id, file := v["Id"], v["FragmentPath"]
		if v["LoadState"] != "loaded" || !strings.HasSuffix(id, ".service") || file == "" || strings.HasPrefix(id, "user@") || strings.HasPrefix(id, "user-runtime-dir@") {
			continue
		}
		byHand := installedByHand(file)
		once := v["Type"] == "oneshot"
		u := Unit{ID: id, Name: cmp.Or(v["Description"], strings.TrimSuffix(id, ".service")), User: user}
		switch v["ActiveState"] {
		case "failed":
			u.State = StateFailed
		case "active", "reloading":
			if once {
				continue // it did its work and is over
			}
			u.State = StatusRunning
		case "activating":
			if once {
				continue
			}
			// Between two attempts to start: it does not run.
			u.State = StatusRunning
			if v["SubState"] == "auto-restart" {
				u.State = StateFailed
			}
		default:
			if once || !byHand || v["UnitFileState"] != "enabled" {
				continue
			}
			u.State = StatusStopped
		}
		u.Main = !ownUnits.MatchString(id) && (byHand || u.State == StateFailed)
		if u.State == StatusRunning {
			// "[not set]" and the largest number both mean that it is not counted.
			if n, err := strconv.ParseInt(v["MemoryCurrent"], 10, 64); err == nil && n > 0 && n < 1<<50 {
				u.MemoryBytes = n
			}
			if at, err := time.Parse("Mon 2006-01-02 15:04:05 MST", v["ActiveEnterTimestamp"]); err == nil {
				u.Since = at.UTC().Format(time.RFC3339)
			}
		}
		units = append(units, u)
	}
	return units
}

// installedByHand tells units that a person or an installer put there from those
// of the distribution's packages, which are under /usr/lib or made in /run.
func installedByHand(file string) bool {
	return strings.HasPrefix(file, "/etc/systemd/") || strings.HasPrefix(file, "/usr/local/") || strings.Contains(file, "/.config/systemd/") || strings.Contains(file, "/.local/share/systemd/")
}

// unitOf finds the unit in a control group, for the account uid or the system.
func unitOf(cgroup string, uid int) (id string, user, ok bool) {
	parts := strings.Split(path.Clean(cgroup), "/")
	mine := "user@" + strconv.Itoa(uid) + ".service"
	for _, p := range parts {
		switch {
		case p == mine:
			user = true
		case strings.HasPrefix(p, "user@"):
			return "", false, false // another account
		case strings.HasSuffix(p, ".service"):
			return p, user, true
		}
	}
	return "", false, false
}

// parseListeners reads `ss -ltnHe` and returns the ports by "user/unit".
func parseListeners(out string, uid int) map[string][]Port {
	found := map[string][]Port{}
	for _, line := range strings.Split(out, "\n") {
		f := strings.Fields(line)
		if len(f) < 5 {
			continue
		}
		cut := strings.LastIndex(f[3], ":")
		if cut < 0 {
			continue
		}
		port, err := strconv.Atoi(f[3][cut+1:])
		if err != nil || port < 1 || port > 65535 {
			continue
		}
		cgroup := ""
		for _, part := range f[5:] {
			if c, ok := strings.CutPrefix(part, "cgroup:"); ok {
				cgroup = c
			}
		}
		id, user, ok := unitOf(cgroup, uid)
		if !ok {
			continue
		}
		host := strings.Trim(f[3][:cut], "[]")
		local := strings.HasPrefix(host, "127.") || host == "::1" || strings.HasPrefix(host, "::ffff:127.")
		key := unitKey(id, user)
		if i := slices.IndexFunc(found[key], func(p Port) bool { return p.Port == port }); i >= 0 {
			found[key][i].Local = found[key][i].Local && local
			continue
		}
		found[key] = append(found[key], Port{Port: port, Local: local})
	}
	return found
}

func unitKey(id string, user bool) string { return strconv.FormatBool(user) + "/" + id }

// joinUnits adds the ports to the units and decides what is worth showing first.
// Units that covered already names, by id or by port, are shown elsewhere too and
// so are not among the main ones. They stay in the list: whoever watches one
// would otherwise be told that it is gone.
func joinUnits(units []Unit, ports map[string][]Port, coveredIDs []string, coveredPorts []int) []Unit {
	out := []Unit{}
	for _, u := range units {
		u.Ports = ports[unitKey(u.ID, u.User)]
		slices.SortFunc(u.Ports, func(a, b Port) int { return a.Port - b.Port })
		u.Ports = u.Ports[:min(len(u.Ports), maxUnitPorts)]
		if len(u.Ports) > 0 && !systemUnits.MatchString(u.ID) && !ownUnits.MatchString(u.ID) {
			u.Main = true
		}
		if slices.Contains(coveredIDs, u.ID) || slices.ContainsFunc(u.Ports, func(p Port) bool { return slices.Contains(coveredPorts, p.Port) }) {
			u.Main = false
		}
		out = append(out, u)
	}
	slices.SortFunc(out, func(a, b Unit) int {
		if a.Main != b.Main {
			if a.Main {
				return -1
			}
			return 1
		}
		return cmp.Or(cmp.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)), cmp.Compare(a.ID, b.ID))
	})
	return out[:min(len(out), maxUnits)]
}

// webPages remembers what a port answered. Each start of a unit is asked once,
// so that Orbit does not fill its log.
type webPages struct {
	mu    sync.Mutex
	known map[string]webPage
}

type webPage struct {
	since string
	web   bool
	title string
	tries int
}

var titleRe = regexp.MustCompile(`(?is)<title[^>]*>(.*?)</title>`)

// parseTitle returns the title of a page as one short line.
func parseTitle(body string) string {
	m := titleRe.FindStringSubmatch(body)
	if m == nil {
		return ""
	}
	t := []rune(strings.Join(strings.Fields(html.UnescapeString(m[1])), " "))
	return string(t[:min(len(t), 60)])
}

func askWeb(ctx context.Context, port int) (web bool, title string) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://127.0.0.1:"+strconv.Itoa(port)+"/", nil)
	if err != nil {
		return false, ""
	}
	res, err := localHTTP.Do(req)
	if err != nil {
		return false, ""
	}
	defer res.Body.Close()
	html := strings.Contains(res.Header.Get("Content-Type"), "html")
	if !html && (res.StatusCode < 300 || res.StatusCode >= 400) {
		return false, "" // an interface for programs, nothing to open
	}
	body, _ := io.ReadAll(io.LimitReader(res.Body, 256<<10))
	return true, parseTitle(string(body))
}

func (w *webPages) fill(ctx context.Context, units []Unit) {
	w.mu.Lock()
	defer w.mu.Unlock()
	var wg sync.WaitGroup
	var mu sync.Mutex
	next := map[string]webPage{}
	for i := range units {
		u := &units[i]
		if !u.Main || u.State != StatusRunning {
			continue
		}
		for j := range u.Ports {
			p := &u.Ports[j]
			if slices.Contains(notWeb, p.Port) {
				continue
			}
			key := unitKey(u.ID, u.User) + ":" + strconv.Itoa(p.Port)
			page := w.known[key]
			if page.since != u.Since {
				page = webPage{since: u.Since}
			}
			wg.Add(1)
			go func() {
				defer wg.Done()
				if !page.web && page.tries < webTries { // it may still be starting
					page.tries++
					page.web, page.title = askWeb(ctx, p.Port)
				}
				p.Web, p.Title = page.web, page.title
				mu.Lock()
				next[key] = page
				mu.Unlock()
			}()
		}
	}
	wg.Wait()
	w.known = next
}

// seenUnits remembers the main units that ran, because a system does not name
// every service that was stopped.
type seenUnits struct {
	mu   sync.Mutex
	seen map[string]Unit
}

func (s *seenUnits) withStopped(units []Unit) []Unit {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.seen == nil {
		s.seen = map[string]Unit{}
	}
	named := map[string]bool{}
	account := false // the services of the agent's account were read as well
	for _, u := range units {
		named[unitKey(u.ID, u.User)] = true
		account = account || u.User
		if u.Main && u.State == StatusRunning && len(s.seen) < maxUnits {
			s.seen[unitKey(u.ID, u.User)] = Unit{ID: u.ID, Name: u.Name, User: u.User, Main: true, State: StatusStopped}
		}
	}
	for key, u := range s.seen {
		if !named[key] && (account || !u.User) {
			units = append(units, u)
		}
	}
	return units
}

// probeUnits reports the services of the system. others were found before and
// are not listed twice.
func (p *Prober) probeUnits(ctx context.Context, others []Service) (Service, bool) {
	units, ports, ok := p.units(ctx)
	if !ok {
		return Service{}, false
	}
	ids, busy := []string{}, []int{}
	for _, a := range p.allApps() {
		if a.Unit != "" {
			ids = append(ids, a.Unit, a.Unit+".service")
		}
	}
	for _, s := range others {
		if s.Status != StatusRunning {
			continue
		}
		if _, port, found := strings.Cut(s.Endpoint, ":"); found {
			if n, err := strconv.Atoi(port); err == nil {
				busy = append(busy, n)
			}
		}
	}
	units = joinUnits(p.seen.withStopped(units), ports, ids, busy)
	p.pages.fill(ctx, units)
	return Service{ID: "system", Name: "System services", Status: StatusRunning, Units: units, CheckedAt: time.Now().UTC()}, len(units) > 0
}

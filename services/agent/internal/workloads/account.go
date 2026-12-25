package workloads

// The account that runs workloads: made and removed by a person with
// administrator rights, once, through "compute-hub-agent workloads setup" and
// "remove". No running program of Orbit calls anything in this file.

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	AccountName = "orbit-workloads"
	accountHome = "/home/" + AccountName
	// The mark says that Orbit made the account. It belongs to root, so the
	// account cannot fake or delete it.
	markPath = "/var/lib/orbit-workloads/account"
	// ownPath exists when the owner allows images that Orbit does not ship. It
	// belongs to root too: neither core nor the account can change the answer.
	ownPath    = "/var/lib/orbit-workloads/own-images"
	sliceFile  = "50-orbit-workloads.conf"
	AgentUnit  = "orbit-workloads.service"
	reservedMB = 2048 // for the system and Orbit
	leastMB    = 1024
)

// Install is everything the setup needs, passed on standard input and not as
// arguments, which every user of the device could read.
type Install struct {
	// MemoryMB 0 keeps the present limit.
	MemoryMB int `json:"memory_mb"`
	// OwnImages is nil when the answer stays as it is.
	OwnImages *bool `json:"own_images,omitempty"`
	// ServerURL is how the account reaches Orbit.
	ServerURL string `json:"server_url"`
	// Config is the agent config of the account; empty keeps the present one.
	Config string `json:"config,omitempty"`
}

// needed are the programs that setup and workloads use.
var needed = []string{"podman", "newuidmap", "newgidmap", "systemctl", "loginctl", "runuser", "useradd", "userdel", "passwd"}

// Preflight says what is missing before anything is changed.
func Preflight() error {
	var missing []string
	for _, name := range needed {
		if _, err := findRoot(name); err != nil {
			missing = append(missing, name)
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("not installed on this device: %s (on Debian and Ubuntu: sudo apt install podman uidmap)", strings.Join(missing, ", "))
	}
	if _, err := os.Stat("/sys/fs/cgroup/cgroup.controllers"); err != nil {
		return errors.New("this system uses the old control groups (v1), which cannot limit an account's containers")
	}
	return nil
}

// findRoot looks in the system's own directories only: a program of the same
// name in somebody's PATH must never run with administrator rights.
func findRoot(name string) (string, error) {
	for _, dir := range []string{"/usr/sbin", "/usr/bin", "/sbin", "/bin"} {
		path := filepath.Join(dir, name)
		if st, err := os.Stat(path); err == nil && st.Mode().IsRegular() {
			return path, nil
		}
	}
	return "", errors.New(name + " is not installed")
}

// root runs one system program with a clean environment.
func root(stdin io.Reader, name string, args ...string) (string, error) {
	path, err := findRoot(name)
	if err != nil {
		return "", err
	}
	cmd := exec.Command(path, args...)
	cmd.Dir = "/"
	cmd.Env = []string{"PATH=/usr/sbin:/usr/bin:/sbin:/bin", "LANG=C.UTF-8"}
	var out, errs bytes.Buffer
	cmd.Stdin, cmd.Stdout, cmd.Stderr = stdin, &out, &errs
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(errs.String())
		if msg == "" {
			msg = err.Error()
		}
		return "", fmt.Errorf("%s: %s", name, msg)
	}
	return strings.TrimSpace(out.String()), nil
}

// inside runs a program as the workload account. Everything in its home is
// written this way: as root, a link placed there could lead anywhere.
func inside(uid int, stdin io.Reader, args ...string) (string, error) {
	run := fmt.Sprintf("/run/user/%d", uid)
	return root(stdin, "runuser", append([]string{"-u", AccountName, "--", "/usr/bin/env", "-i",
		"HOME=" + accountHome, "USER=" + AccountName, "LANG=C.UTF-8", "PATH=/usr/bin:/bin",
		"XDG_RUNTIME_DIR=" + run, "DBUS_SESSION_BUS_ADDRESS=unix:path=" + run + "/bus"}, args...)...)
}

func writeInside(uid int, path, mode string, content io.Reader) error {
	if _, err := inside(uid, nil, "mkdir", "-p", "-m", "700", filepath.Dir(path)); err != nil {
		return err
	}
	if _, err := inside(uid, content, "dd", "of="+path+".new", "status=none", "bs=1M"); err != nil {
		return err
	}
	if _, err := inside(uid, nil, "chmod", mode, path+".new"); err != nil {
		return err
	}
	_, err := inside(uid, nil, "mv", "-f", path+".new", path)
	return err
}

// accountID finds the account. ours is false when it exists but Orbit did not make it.
func accountID() (uid int, exists, ours bool) {
	line, err := root(nil, "getent", "passwd", AccountName)
	if err != nil {
		return 0, false, false
	}
	fields := strings.Split(line, ":")
	if len(fields) < 7 {
		return 0, true, false
	}
	uid, err = strconv.Atoi(fields[2])
	_, markErr := os.Stat(markPath)
	return uid, true, err == nil && uid >= 1000 && fields[5] == accountHome && markErr == nil
}

func totalMemoryMB() int {
	raw, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return 0
	}
	for line := range strings.Lines(string(raw)) {
		if f := strings.Fields(line); len(f) >= 2 && f[0] == "MemTotal:" {
			kb, _ := strconv.Atoi(f[1])
			return kb / 1024
		}
	}
	return 0
}

// accountMemory chooses the limit of all workloads together.
func accountMemory(wantedMB, totalMB int) (int, error) {
	if wantedMB == 0 {
		wantedMB = totalMB - reservedMB
	}
	if wantedMB < leastMB || wantedMB > totalMB-leastMB {
		return 0, fmt.Errorf("workloads can get %d to %d MB on this device (it has %d MB); choose with --memory", leastMB, max(leastMB, totalMB-leastMB), totalMB)
	}
	return wantedMB, nil
}

// presentLimit reads the memory limit from a file that sliceLimits wrote.
func presentLimit(conf string) int {
	for line := range strings.Lines(conf) {
		if v, ok := strings.CutPrefix(strings.TrimSpace(line), "MemoryMax="); ok {
			mb, _ := strconv.Atoi(strings.TrimSuffix(v, "M"))
			return mb
		}
	}
	return 0
}

func allowOwnImages(allow bool) error {
	if allow {
		return os.WriteFile(ownPath, []byte("allowed by the owner of this device\n"), 0o644)
	}
	if err := os.Remove(ownPath); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

var private = []netip.Prefix{
	netip.MustParsePrefix("10.0.0.0/8"), netip.MustParsePrefix("172.16.0.0/12"), netip.MustParsePrefix("192.168.0.0/16"),
	netip.MustParsePrefix("169.254.0.0/16"), netip.MustParsePrefix("100.64.0.0/10"), netip.MustParsePrefix("fc00::/7"), netip.MustParsePrefix("fe80::/10"),
}

// exceptions are private addresses that the account cannot work without.
func exceptions(addrs []netip.Addr) (out []string) {
	for _, a := range addrs {
		a = a.Unmap().WithZone("")
		if slices.ContainsFunc(private, func(p netip.Prefix) bool { return p.Contains(a) }) && !slices.Contains(out, a.String()) {
			out = append(out, a.String())
		}
	}
	return out
}

func serverAddrs(serverURL string) ([]netip.Addr, error) {
	u, err := url.Parse(serverURL)
	if err != nil || u.Hostname() == "" {
		return nil, errors.New("the address of Orbit is not valid")
	}
	ips, err := net.LookupIP(u.Hostname())
	if err != nil {
		return nil, errors.New("the address of Orbit could not be looked up: " + err.Error())
	}
	var out []netip.Addr
	for _, ip := range ips {
		if a, ok := netip.AddrFromSlice(ip); ok {
			out = append(out, a)
		}
	}
	return out, nil
}

func nameServers(resolvConf string) (out []netip.Addr) {
	for line := range strings.Lines(resolvConf) {
		if f := strings.Fields(line); len(f) >= 2 && f[0] == "nameserver" {
			if a, err := netip.ParseAddr(f[1]); err == nil {
				out = append(out, a)
			}
		}
	}
	return out
}

// sliceLimits holds for everything the account runs, whatever Orbit or a
// container asks for. Only MemoryMax: MemoryHigh would slow all workloads down
// for minutes instead of ending the greedy one.
func sliceLimits(memoryMB int, allowed []string) string {
	deny := make([]string, len(private))
	for i, p := range private {
		deny[i] = p.String()
	}
	// 10.89.0.0/16 and 169.254.1.1 are inside the containers' own network.
	allow := append([]string{"localhost", "10.89.0.0/16", "169.254.1.1"}, allowed...)
	return fmt.Sprintf(`# Written by "compute-hub-agent workloads setup"; removed by "workloads remove".
[Slice]
MemoryMax=%dM
MemorySwapMax=1G
CPUWeight=20
IOWeight=20
TasksMax=4096
IPAddressAllow=%s
IPAddressDeny=%s
`, memoryMB, strings.Join(allow, " "), strings.Join(deny, " "))
}

// agentUnit has no NoNewPrivileges: Podman without root needs newuidmap, which
// that setting blocks. The account has no other way to more rights.
const agentUnit = `[Unit]
Description=Orbit workload agent
StartLimitIntervalSec=0

[Service]
ExecStart=%h/.local/bin/compute-hub-agent run
Restart=always
RestartSec=15

[Install]
WantedBy=default.target
`

const (
	cronDeny = "/etc/cron.deny"
	// cronMark remembers that the setup created cronDeny.
	cronMark = "/var/lib/orbit-workloads/cron-deny-created"
)

// denyCron keeps the account from planning cron jobs: they would run under cron
// and outside the account's limits. Nobody else's rights change.
func denyCron(uid int) error {
	if _, err := findRoot("crontab"); err != nil {
		return nil
	}
	if !cronAllowed(uid) {
		return nil
	}
	old, err := os.ReadFile(cronDeny)
	if errors.Is(err, os.ErrNotExist) {
		// The account may use cron without this file, so everybody may, and a
		// list with one name keeps it that way for all others.
		err = os.WriteFile(cronMark, nil, 0o644)
	}
	if err != nil {
		return err
	}
	if err := os.WriteFile(cronDeny, []byte(withLine(string(old), AccountName)), 0o644); err != nil {
		return err
	}
	if cronAllowed(uid) {
		return errors.New("the account can still plan cron jobs, which would run outside its limits")
	}
	return nil
}

func cronAllowed(uid int) bool {
	_, err := inside(uid, nil, "crontab", "-l")
	return err == nil || !strings.Contains(err.Error(), "not allowed")
}

func allowCron() error {
	old, err := os.ReadFile(cronDeny)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	rest := withoutLine(string(old), AccountName)
	if _, err := os.Stat(cronMark); err == nil && strings.TrimSpace(rest) == "" {
		return os.Remove(cronDeny)
	}
	if rest == string(old) {
		return nil
	}
	return os.WriteFile(cronDeny, []byte(rest), 0o644)
}

func withLine(text, line string) string {
	text = withoutLine(text, line)
	if text != "" && !strings.HasSuffix(text, "\n") {
		text += "\n"
	}
	return text + line + "\n"
}

func withoutLine(text, line string) string {
	var out strings.Builder
	for l := range strings.Lines(text) {
		if strings.TrimSpace(l) != line {
			out.WriteString(l)
		}
	}
	return out.String()
}

func dropInDir(uid int) string { return fmt.Sprintf("/etc/systemd/system/user-%d.slice.d", uid) }

// Setup creates the account or brings an existing one up to date. program is
// the agent to install; say reports each step.
func Setup(in Install, program string, say func(string)) error {
	if os.Getuid() != 0 {
		return errors.New("this step needs administrator rights")
	}
	if err := Preflight(); err != nil {
		return err
	}
	uid, exists, ours := accountID()
	if in.MemoryMB == 0 && exists && ours {
		old, _ := os.ReadFile(filepath.Join(dropInDir(uid), sliceFile))
		in.MemoryMB = presentLimit(string(old))
	}
	memory, err := accountMemory(in.MemoryMB, totalMemoryMB())
	if err != nil {
		return err
	}
	addrs, err := serverAddrs(in.ServerURL)
	if err != nil {
		return err
	}
	resolv, _ := os.ReadFile("/etc/resolv.conf")
	allowed := exceptions(append(addrs, nameServers(string(resolv))...))

	if exists && !ours {
		return errors.New("there is an account called " + AccountName + " that Orbit did not create; nothing was changed")
	}
	if !exists {
		if in.Config == "" {
			return errors.New("this device has no workload account yet; create a setup token in Orbit and pass it with --token")
		}
		if err := os.MkdirAll(filepath.Dir(markPath), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(markPath, []byte("created by orbit\n"), 0o644); err != nil {
			return err
		}
		if _, err := root(nil, "useradd", "--create-home", "--home-dir", accountHome, "--shell", "/usr/sbin/nologin", "--comment", "Orbit workloads", AccountName); err != nil {
			_ = os.RemoveAll(filepath.Dir(markPath))
			return err
		}
		if uid, _, ours = accountID(); !ours {
			return errors.New("the new account is not usable; remove it with: compute-hub-agent workloads remove")
		}
		say("Created the account " + AccountName + ". Nobody can log in with it.")
	}
	// All of the following can be repeated.
	if _, err := root(nil, "passwd", "--lock", AccountName); err != nil {
		return err
	}
	if _, err := inside(uid, nil, "chmod", "700", accountHome); err != nil {
		return err
	}
	if err := os.MkdirAll(dropInDir(uid), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dropInDir(uid), sliceFile), []byte(sliceLimits(memory, allowed)), 0o644); err != nil {
		return err
	}
	if _, err := root(nil, "systemctl", "daemon-reload"); err != nil {
		return err
	}
	say(fmt.Sprintf("Limited it to %d MB of memory in total, low priority, and the internet without your home network and tailnet.", memory))
	if len(allowed) > 0 {
		say("It can still reach " + strings.Join(allowed, ", ") + ", which it needs for Orbit or for looking up names.")
	}
	if in.OwnImages != nil {
		if err := allowOwnImages(*in.OwnImages); err != nil {
			return err
		}
		if *in.OwnImages {
			say("Allowed images that do not come with Orbit. An administrator of Orbit can now run any program inside these limits.")
		} else {
			say("Only applications that come with Orbit may run. Others are stopped; their data stays.")
		}
	}
	if err := denyCron(uid); err != nil {
		return err
	}
	if _, err := root(nil, "loginctl", "enable-linger", AccountName); err != nil {
		return err
	}
	if err := waitFor(30*time.Second, func() bool {
		_, err := inside(uid, nil, "systemctl", "--user", "show", "-P", "Version")
		return err == nil
	}); err != nil {
		return errors.New("the services of the new account did not start")
	}

	agent, err := os.Open(program)
	if err != nil {
		return err
	}
	defer agent.Close()
	if err := writeInside(uid, accountHome+"/.local/bin/compute-hub-agent", "700", agent); err != nil {
		return err
	}
	if in.Config != "" {
		if err := writeInside(uid, accountHome+"/.config/compute-hub/agent.json", "600", strings.NewReader(in.Config)); err != nil {
			return err
		}
	}
	if err := writeInside(uid, accountHome+"/.config/systemd/user/"+AgentUnit, "600", strings.NewReader(agentUnit)); err != nil {
		return err
	}
	for _, args := range [][]string{{"daemon-reload"}, {"enable", AgentUnit}, {"restart", AgentUnit}} {
		if _, err := inside(uid, nil, append([]string{"systemctl", "--user"}, args...)...); err != nil {
			return err
		}
	}
	time.Sleep(3 * time.Second)
	if state, _ := inside(uid, nil, "systemctl", "--user", "show", "-P", "SubState", AgentUnit); state != "running" {
		return errors.New("the workload agent does not stay up (" + state + "); see: sudo journalctl _UID=" + strconv.Itoa(uid) + " -n 50")
	}
	say("Installed the workload agent in it and started it. Nothing with administrator rights stays behind.")
	return nil
}

func waitFor(limit time.Duration, ok func() bool) error {
	for end := time.Now().Add(limit); time.Now().Before(end); time.Sleep(500 * time.Millisecond) {
		if ok() {
			return nil
		}
	}
	return errors.New("timed out")
}

// storedVolumes lists the data that deleting the account would delete.
func storedVolumes() ([]string, error) {
	entries, err := os.ReadDir(accountHome + "/.local/share/containers/storage/volumes")
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	var names []string
	for _, e := range entries {
		if e.IsDir() {
			names = append(names, e.Name())
		}
	}
	return names, err
}

// Remove deletes the account and everything that Setup made.
func Remove(deleteData bool, say func(string)) error {
	if os.Getuid() != 0 {
		return errors.New("this step needs administrator rights")
	}
	uid, exists, ours := accountID()
	if exists && !ours {
		return errors.New("Orbit did not create the account " + AccountName + "; nothing was changed")
	}
	if !exists {
		_ = os.RemoveAll(filepath.Dir(markPath))
		return errors.New("this device has no workload account")
	}
	data, err := storedVolumes()
	if err != nil {
		return err
	}
	if len(data) > 0 && !deleteData {
		return fmt.Errorf("the workloads still have data here: %s. Nothing was changed. To delete it for good, add --delete-data", strings.Join(data, ", "))
	}
	// Containers get the time to save before everything of the account ends.
	if units, err := inside(uid, nil, "systemctl", "--user", "list-units", "--plain", "--no-legend", "--state=active", "orbit-wl_*.service"); err == nil {
		names := []string{"systemctl", "--user", "stop", AgentUnit}
		for scan := bufio.NewScanner(strings.NewReader(units)); scan.Scan(); {
			if f := strings.Fields(scan.Text()); len(f) > 0 && strings.HasPrefix(f[0], "orbit-wl_") {
				names = append(names, f[0])
			}
		}
		_, _ = inside(uid, nil, names...)
	}
	id := strconv.Itoa(uid)
	_, _ = root(nil, "loginctl", "disable-linger", AccountName)
	_, _ = root(nil, "loginctl", "terminate-user", AccountName)
	_, _ = root(nil, "systemctl", "stop", "user@"+id+".service", "user-"+id+".slice")
	err = waitFor(30*time.Second, func() bool {
		_, _ = root(nil, "pkill", "-KILL", "-u", id)
		_, running := root(nil, "pgrep", "-u", id)
		return running != nil
	})
	if err != nil {
		return errors.New("some programs of the account do not end; restart the device and try again")
	}
	if _, err := root(nil, "userdel", "--remove", AccountName); err != nil {
		if _, exists, _ := accountID(); exists {
			return err
		}
		say("Note: " + err.Error()) // such as a mail folder that never existed
	}
	_ = os.Remove(filepath.Join(dropInDir(uid), sliceFile))
	_ = os.Remove(dropInDir(uid)) // only if nobody else put something there
	if err := allowCron(); err != nil {
		say("Note: remove the line " + AccountName + " from " + cronDeny + " by hand: " + err.Error())
	}
	_ = os.RemoveAll(filepath.Dir(markPath))
	if _, err := root(nil, "systemctl", "daemon-reload"); err != nil {
		return err
	}
	if _, err := os.Stat(accountHome); err == nil {
		return errors.New("the account is gone, but " + accountHome + " could not be deleted completely")
	}
	say("Removed the account " + AccountName + ", its limits, containers, images and data.")
	return nil
}

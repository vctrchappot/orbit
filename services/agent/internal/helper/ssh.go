package helper

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/vctr/compute-hub/services/agent/internal/authkeys"
	"github.com/vctr/compute-hub/services/agent/internal/host"
	"github.com/vctr/compute-hub/services/agent/internal/sshconf"
)

// sshPaths are where a platform keeps its SSH server.
type sshPaths struct{ config, dropIn, binary string }

func pathsFor(goos string) sshPaths {
	if goos == "windows" {
		return sshPaths{config: `C:\ProgramData\ssh\sshd_config`, binary: `C:\Windows\System32\OpenSSH\sshd.exe`}
	}
	return sshPaths{config: "/etc/ssh/sshd_config", dropIn: "/etc/ssh/sshd_config.d/" + sshconf.DropIn, binary: "/usr/sbin/sshd"}
}

type sshServer struct {
	sys   host.System
	paths sshPaths
	// dial reports whether an SSH server answers on a local port.
	dial func(ctx context.Context, port int) bool
	// homes returns the home directory of a user.
	homes func(user string) (string, bool)
	// pause is the time between two attempts to reach the server after a change.
	pause time.Duration
}

func newSSH(sys host.System) *sshServer {
	return &sshServer{sys: sys, paths: pathsFor(sys.OS()), dial: DialSSH, homes: homeOf, pause: 250 * time.Millisecond}
}

// DialSSH connects to a port on this machine and waits for an SSH greeting.
func DialSSH(ctx context.Context, port int) bool {
	d := net.Dialer{Timeout: 2 * time.Second}
	for _, addr := range []string{"127.0.0.1", "::1"} {
		conn, err := d.DialContext(ctx, "tcp", net.JoinHostPort(addr, strconv.Itoa(port)))
		if err != nil {
			continue
		}
		_ = conn.SetDeadline(time.Now().Add(3 * time.Second))
		line, _ := bufio.NewReaderSize(conn, 256).ReadString('\n')
		conn.Close()
		if strings.HasPrefix(line, "SSH-") {
			return true
		}
	}
	return false
}

func (s *sshServer) installed() bool {
	return s.sys.Exists(s.paths.binary) && s.sys.Exists(s.paths.config)
}

func (s *sshServer) effective(ctx context.Context) (sshconf.Effective, error) {
	parsed, err := sshconf.Parse(s.sys, s.paths.config)
	if err != nil {
		return sshconf.Effective{}, err
	}
	out, err := s.sys.Run(ctx, s.paths.binary, "-T")
	if err != nil {
		return parsed.Effective(), err
	}
	e := sshconf.FromDump(out)
	e.Overrides = parsed.Overrides
	if e.AllowUsers == nil {
		e.AllowUsers = []string{}
	}
	return e, nil
}

// target decides where Orbit's settings go: a drop-in where it wins, otherwise
// a marked block at the top of the main file.
func (s *sshServer) target() (file string, current string, dropIn bool, err error) {
	if s.paths.dropIn != "" {
		parsed, err := sshconf.Parse(s.sys, s.paths.config)
		if err != nil {
			return "", "", false, err
		}
		if parsed.DropInFirst {
			raw, err := s.sys.ReadFile(s.paths.dropIn)
			if err != nil && !errors.Is(err, os.ErrNotExist) {
				return "", "", false, err
			}
			return s.paths.dropIn, string(raw), true, nil
		}
	}
	raw, err := s.sys.ReadFile(s.paths.config)
	return s.paths.config, string(raw), false, err
}

// overlay shows the parser a file that is not written yet.
type overlay struct {
	host.System
	path, text string
}

func (o overlay) ReadFile(p string) ([]byte, error) {
	if p == o.path {
		return []byte(o.text), nil
	}
	return o.System.ReadFile(p)
}

func (o overlay) Glob(pattern string) ([]string, error) {
	found, err := o.System.Glob(pattern)
	match := path.Match
	if o.OS() == "windows" {
		match = filepath.Match
	}
	if ok, _ := match(pattern, o.path); ok && !slices.Contains(found, o.path) {
		found = append(found, o.path)
	}
	return found, err
}

const dropInHeader = "# Managed by Orbit. Changes made here are overwritten; use the dashboard.\n"

// render returns the file with the wanted settings merged into Orbit's part.
func (s *sshServer) render(want sshconf.Settings) (file, text string, err error) {
	file, current, dropIn, err := s.target()
	if err != nil {
		return "", "", err
	}
	if dropIn {
		return file, dropInHeader + sshconf.Managed(current).Merge(want).Render(), nil
	}
	block, _ := sshconf.SplitBlock(current)
	return file, sshconf.WithBlock(current, sshconf.Managed(block).Merge(want)), nil
}

// check refuses a change that sshd would not accept, that would not take
// effect, or that would leave nobody able to sign in.
func (s *sshServer) check(ctx context.Context, want sshconf.Settings, now sshconf.Effective, scratch string) (sshconf.Effective, []string, error) {
	var none sshconf.Effective
	if !s.installed() {
		return none, nil, refuse("no_ssh", "No SSH server is installed on this device.")
	}
	if err := want.Validate(); err != nil {
		return none, nil, refuse("invalid", "%s", err)
	}
	if want.Ports != nil && s.sys.OS() == "darwin" {
		return none, nil, refuse("unsupported", "macOS decides the SSH port itself; it cannot be changed here.")
	}
	file, text, err := s.render(want)
	if err != nil {
		return none, nil, err
	}
	parsed, err := sshconf.Parse(overlay{s.sys, file, text}, s.paths.config)
	if err != nil {
		return none, nil, err
	}
	next := parsed.Effective()
	if conflicts := sshconf.Conflicts(want, next); len(conflicts) > 0 {
		return none, nil, refuse("conflict", "Another line in the SSH configuration also sets %s, so the change would not take effect. Remove it there first (%s).", strings.Join(conflicts, ", "), strings.Join(parsed.Paths, ", "))
	}
	// sshd itself has the last word on syntax. Values given twice do no harm here.
	main, err := s.sys.ReadFile(s.paths.config)
	if err != nil {
		return none, nil, err
	}
	candidate := text
	if file != s.paths.config {
		candidate = text + string(main)
	}
	tmp := path.Join(scratch, "sshd_config.check")
	if s.sys.OS() == "windows" {
		tmp = filepath.Join(scratch, "sshd_config.check")
	}
	if err := s.sys.WriteFile(tmp, []byte(candidate), 0o600); err != nil {
		return none, nil, err
	}
	defer func() { _ = s.sys.Remove(tmp) }()
	if _, err := s.sys.Run(ctx, s.paths.binary, "-t", "-f", tmp); err != nil {
		return none, nil, refuse("rejected", "The SSH server does not accept this configuration: %s", err)
	}

	if !next.PasswordAuth && !next.PubkeyAuth {
		return none, nil, refuse("lockout", "This would turn off both password and key login. Nobody could sign in any more.")
	}
	var warnings []string
	if !next.PasswordAuth || len(next.AllowUsers) > 0 {
		users := next.AllowUsers
		if len(users) == 0 {
			users = s.loginUsers()
		}
		if !next.PasswordAuth && !slices.ContainsFunc(users, func(u string) bool { return s.hasKey(u, next) }) {
			return none, nil, refuse("lockout", "Without password login somebody needs a key, but no allowed user on this device has one. Add a key first.")
		}
	}
	for _, o := range next.Overrides {
		warnings = append(warnings, "A Match block sets “"+o+"” for some connections and still applies to them.")
	}
	return next, warnings, nil
}

// loginUsers lists the accounts with a home directory, and root.
func (s *sshServer) loginUsers() []string {
	var out []string
	pattern := "/home/*/.ssh/authorized_keys"
	switch s.sys.OS() {
	case "darwin":
		pattern = "/Users/*/.ssh/authorized_keys"
	case "windows":
		pattern = `C:\Users\*\.ssh\authorized_keys`
	}
	files, _ := s.sys.Glob(pattern)
	for _, f := range files {
		out = append(out, filepath.Base(filepath.Dir(filepath.Dir(f))))
	}
	return append(out, "root")
}

// hasKey says whether a user could sign in with a key that has not expired.
func (s *sshServer) hasKey(user string, e sshconf.Effective) bool {
	if user == "root" && e.RootLogin == "no" {
		return false
	}
	home, ok := s.homes(user)
	if !ok {
		return false
	}
	files := []string{path.Join(filepath.ToSlash(home), ".ssh", "authorized_keys")}
	if s.sys.OS() == "windows" {
		files = []string{filepath.Join(home, ".ssh", "authorized_keys"), `C:\ProgramData\ssh\administrators_authorized_keys`}
	}
	for _, f := range files {
		raw, err := s.sys.ReadFile(f)
		if err != nil {
			continue
		}
		for _, k := range authkeys.Parse(string(raw)) {
			// Orbit's own test keys sign in to nothing.
			if !strings.Contains(k.Options, `command="true"`) {
				return true
			}
		}
	}
	return false
}

func (s *sshServer) backup(dir string) error {
	file, current, _, err := s.target()
	if err != nil {
		return err
	}
	existed := "new"
	if s.sys.Exists(file) {
		existed = "old"
	}
	return errors.Join(
		s.sys.WriteFile(joinFor(s.sys, dir, "ssh.txt"), []byte(existed+"\n"+file), 0o600),
		s.sys.WriteFile(joinFor(s.sys, dir, "ssh.conf"), []byte(current), 0o600))
}

func joinFor(sys host.System, elem ...string) string {
	if sys.OS() == "windows" {
		return strings.Join(elem, `\`)
	}
	return path.Join(elem...)
}

func (s *sshServer) restore(ctx context.Context, dir string) error {
	info, err := s.sys.ReadFile(joinFor(s.sys, dir, "ssh.txt"))
	if err != nil {
		return err
	}
	existed, file, _ := strings.Cut(string(info), "\n")
	if file != s.paths.config && (s.paths.dropIn == "" || file != s.paths.dropIn) {
		return fmt.Errorf("the backup names an unexpected file")
	}
	if existed == "new" {
		if err := s.sys.Remove(file); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return s.reload(ctx)
	}
	raw, err := s.sys.ReadFile(joinFor(s.sys, dir, "ssh.conf"))
	if err != nil {
		return err
	}
	if err := s.sys.WriteFile(file, raw, 0o644); err != nil {
		return err
	}
	return s.reload(ctx)
}

// reload makes sshd read its files again. Open connections stay.
func (s *sshServer) reload(ctx context.Context) error {
	switch s.sys.OS() {
	case "darwin":
		return nil // launchd starts sshd anew for every connection
	case "windows":
		_, err := s.sys.Run(ctx, "powershell.exe", "-NoProfile", "-NonInteractive", "-Command", "if ((Get-Service sshd).Status -eq 'Running') { Restart-Service sshd }")
		return err
	}
	unit := s.unit(ctx)
	s.resetLimits(ctx, unit)
	// With socket activation the port belongs to the socket unit. A socket that
	// failed before counts too: without it nothing listens.
	out, _ := s.sys.Run(ctx, "systemctl", "is-active", "ssh.socket")
	if state := strings.TrimSpace(out); state == "active" || state == "failed" {
		if _, err := s.sys.Run(ctx, "systemctl", "daemon-reload"); err != nil {
			return err
		}
		if _, err := s.sys.Run(ctx, "systemctl", "restart", "ssh.socket"); err != nil {
			return s.revive(ctx)
		}
	}
	_, err := s.sys.Run(ctx, "systemctl", "try-reload-or-restart", unit)
	return err
}

func (s *sshServer) unit(ctx context.Context) string {
	if _, err := s.sys.Run(ctx, "systemctl", "cat", "ssh.service"); err != nil {
		return "sshd"
	}
	return "ssh"
}

// resetLimits lets the next start through. systemd refuses the sixth start of
// a unit within ten seconds, and a refused socket stays closed.
func (s *sshServer) resetLimits(ctx context.Context, unit string) {
	for _, u := range []string{"ssh.socket", unit + ".service"} {
		_, _ = s.sys.Run(ctx, "systemctl", "reset-failed", u) // fails when the unit does not exist
	}
}

// revive starts the SSH server from scratch when a reload was not enough.
func (s *sshServer) revive(ctx context.Context) error {
	if s.sys.OS() != "linux" {
		return s.reload(ctx)
	}
	unit := s.unit(ctx)
	s.resetLimits(ctx, unit)
	if _, err := s.sys.Run(ctx, "systemctl", "is-enabled", "ssh.socket"); err != nil {
		_, err := s.sys.Run(ctx, "systemctl", "restart", unit)
		return err
	}
	// A socket cannot open while its service still runs. Sessions stay.
	_, _ = s.sys.Run(ctx, "systemctl", "stop", unit+".service")
	_, err := s.sys.Run(ctx, "systemctl", "restart", "ssh.socket")
	return err
}

// comeBack makes sure that SSH answers again after a change was undone.
func (s *sshServer) comeBack(ctx context.Context) error {
	now, err := s.effective(ctx)
	if err != nil {
		return fmt.Errorf("the SSH server cannot read its configuration: %w", err)
	}
	if s.silentPort(ctx, now.Ports) == 0 {
		return nil
	}
	err = s.revive(ctx)
	if p := s.silentPort(ctx, now.Ports); p != 0 {
		return errors.Join(fmt.Errorf("the SSH server does not answer on port %d", p), err)
	}
	return nil
}

// silentPort waits a moment for every port and returns one that stays silent, or 0.
func (s *sshServer) silentPort(ctx context.Context, ports []int) int {
	for _, p := range ports {
		ok := false
		for range 20 {
			if ok = s.dial(ctx, p); ok || ctx.Err() != nil {
				break
			}
			time.Sleep(s.pause)
		}
		if !ok {
			return p
		}
	}
	return 0
}

func (s *sshServer) apply(ctx context.Context, want sshconf.Settings) error {
	file, text, err := s.render(want)
	if err != nil {
		return err
	}
	if err := s.sys.WriteFile(file, []byte(text), 0o644); err != nil {
		return err
	}
	return s.reload(ctx)
}

func (s *sshServer) answering(ctx context.Context, ports []int) bool {
	return slices.ContainsFunc(ports, func(p int) bool { return s.dial(ctx, p) })
}

// verify asks sshd what it uses now and connects to it.
func (s *sshServer) verify(ctx context.Context, want sshconf.Settings, wasAnswering bool) error {
	now, err := s.effective(ctx)
	if err != nil {
		return fmt.Errorf("the SSH server cannot read its configuration: %w", err)
	}
	if conflicts := sshconf.Conflicts(want, now); len(conflicts) > 0 {
		return fmt.Errorf("%s did not take effect", strings.Join(conflicts, ", "))
	}
	if !wasAnswering {
		return nil
	}
	if p := s.silentPort(ctx, now.Ports); p != 0 {
		return fmt.Errorf("the SSH server does not answer on port %d", p)
	}
	return nil
}

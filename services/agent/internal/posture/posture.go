// Package posture describes how well a machine is protected. It runs with the
// rights of the agent, changes nothing and says "unknown" where it cannot look.
package posture

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"os/user"
	"path/filepath"
	"sync"
	"time"

	"github.com/vctr/compute-hub/services/agent/internal/authkeys"
	"github.com/vctr/compute-hub/services/agent/internal/firewall"
	"github.com/vctr/compute-hub/services/agent/internal/helper"
	"github.com/vctr/compute-hub/services/agent/internal/host"
	"github.com/vctr/compute-hub/services/agent/internal/sshconf"
)

// Report is what the control plane rates. A nil part was not found out;
// Unknown says why.
type Report struct {
	CollectedAt time.Time       `json:"collected_at"`
	OS          string          `json:"os"`
	User        string          `json:"user"`
	SSH         *SSH            `json:"ssh,omitempty"`
	Keys        []authkeys.Key  `json:"keys"`
	Firewall    *firewall.State `json:"firewall,omitempty"`
	Ports       []Port          `json:"ports"`
	PublicIP    bool            `json:"public_ip"` // an adapter has a public IPv4 address
	Tailscale   *Tailscale      `json:"tailscale,omitempty"`
	Updates     *Updates        `json:"updates,omitempty"`
	Logins      *Logins         `json:"logins,omitempty"`
	Sessions    []Session       `json:"sessions"`
	Accounts    []Account       `json:"accounts"`
	Privileged  *Privileged     `json:"privileged,omitempty"`
	Protection  Protection      `json:"protection"`
	Helper      Helper          `json:"helper"`
	// Opened are ports of workloads that Orbit opened beyond the tailnet.
	Opened  []Opened          `json:"opened"`
	Unknown map[string]string `json:"unknown"`
}

// Opened is one port that an administrator opened to the home network or, with
// Reach "public", to everybody.
type Opened struct {
	Port     int    `json:"port"`
	Protocol string `json:"protocol"`
	Reach    string `json:"reach"`
	Name     string `json:"name"`
}

type SSH struct {
	Installed bool               `json:"installed"`
	Running   bool               `json:"running"`
	Config    *sshconf.Effective `json:"config,omitempty"`
}

// Port is a TCP port something listens on.
type Port struct {
	Port    int    `json:"port"`
	Address string `json:"address"`
	// Scope is loopback, tailnet, lan, public (a public address) or any (all adapters).
	Scope   string `json:"scope"`
	Process string `json:"process,omitempty"`
}

type Updates struct {
	Total int `json:"total"`
	// Security is nil where the system does not tell the two apart.
	Security  *int       `json:"security,omitempty"`
	Items     []string   `json:"items"`
	Reboot    bool       `json:"reboot"`
	Automatic *bool      `json:"automatic,omitempty"`
	CheckedAt *time.Time `json:"checked_at,omitempty"`
}

// Logins are failed attempts to sign in over SSH during the last day.
type Logins struct {
	Failed  int           `json:"failed"`
	Sources []LoginSource `json:"sources"`
}

type LoginSource struct {
	Address string `json:"address"`
	User    string `json:"user"`
	Count   int    `json:"count"`
}

type Session struct {
	User string `json:"user"`
	Line string `json:"line"`
	From string `json:"from,omitempty"`
}

type Account struct {
	Name  string `json:"name"`
	Admin bool   `json:"admin"`
}

// Privileged are programs that run as root or SYSTEM and do not belong to the
// operating system.
type Privileged struct {
	Total int      `json:"total"`
	Other []string `json:"other"`
}

type Protection struct {
	DiskEncryption *bool `json:"disk_encryption,omitempty"`
	SecureBoot     *bool `json:"secure_boot,omitempty"`
	// SystemIntegrity is SIP, AppArmor/SELinux or UAC.
	SystemIntegrity *bool `json:"system_integrity,omitempty"`
	// ProgramCheck is Gatekeeper or Defender's real-time protection.
	ProgramCheck *bool `json:"program_check,omitempty"`
}

// Helper is the state of the optional privileged part.
type Helper struct {
	Installed bool           `json:"installed"`
	Error     string         `json:"error,omitempty"`
	Status    *helper.Status `json:"status,omitempty"`
}

// Collector gathers a report. Its fields are replaced in tests.
type Collector struct {
	Sys    host.System
	Home   string
	User   string
	Addrs  func() []netip.Addr
	Dial   func(ctx context.Context, port int) bool
	Helper func(ctx context.Context) (helper.Response, error)
	Now    func() time.Time
	// Opened are ports of workloads that an administrator opened beyond the tailnet
	// and that this agent passes on.
	Opened func() []Opened
	// Relayed are UDP ports that this agent itself opens to the tailnet.
	Relayed func() []string
}

func New() *Collector {
	c := &Collector{Sys: host.Real{}, Addrs: addresses, Dial: helper.DialSSH, Now: time.Now,
		Helper: func(ctx context.Context) (helper.Response, error) {
			return helper.Call(ctx, helper.DefaultDirs().Socket, helper.Request{Op: "status"})
		}}
	if u, err := user.Current(); err == nil {
		c.User, c.Home = u.Username, u.HomeDir
	}
	return c
}

func addresses() []netip.Addr {
	var out []netip.Addr
	all, _ := net.InterfaceAddrs()
	for _, a := range all {
		if p, err := netip.ParsePrefix(a.String()); err == nil {
			out = append(out, p.Addr())
		}
	}
	return out
}

// errUnknown carries a reason that is shown to people.
type errUnknown string

func (e errUnknown) Error() string { return string(e) }

// Collect never takes longer than about 25 seconds.
func (c *Collector) Collect(ctx context.Context) Report {
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	r := Report{OS: c.Sys.OS(), User: c.User, Keys: []authkeys.Key{}, Ports: []Port{}, Sessions: []Session{}, Accounts: []Account{}, Unknown: map[string]string{}}
	var mu sync.Mutex
	var wg sync.WaitGroup
	part := func(name string, fn func() (func(), error)) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			set, err := fn()
			mu.Lock()
			defer mu.Unlock()
			if set != nil {
				set()
			}
			if err != nil {
				why := "Not available on this device."
				var known errUnknown
				if errors.As(err, &known) {
					why = string(known)
				} else if ctx.Err() != nil {
					why = "The device took too long to answer."
				}
				r.Unknown[name] = why
			}
		}()
	}
	part("ssh", func() (func(), error) {
		s, err := c.ssh(ctx)
		return func() { r.SSH = &s }, err
	})
	part("keys", func() (func(), error) {
		keys, err := c.keys()
		if err != nil {
			return nil, err
		}
		return func() { r.Keys = keys }, nil
	})
	part("firewall", func() (func(), error) {
		e := firewall.Detect(c.Sys)
		if e == nil {
			return nil, errUnknown("Orbit found neither ufw nor firewalld here.")
		}
		st := e.Read(ctx)
		if st.Enabled == nil {
			return nil, errUnknown("The firewall state cannot be read without the helper.")
		}
		return func() { r.Firewall = &st }, nil
	})
	part("ports", func() (func(), error) {
		ports, err := c.ports(ctx)
		return func() { r.Ports = ports }, err
	})
	part("tailscale", func() (func(), error) {
		ts, err := c.tailscale(ctx)
		return func() { r.Tailscale = ts }, err
	})
	part("updates", func() (func(), error) {
		u, err := c.updates(ctx)
		return func() { r.Updates = u }, err
	})
	part("logins", func() (func(), error) {
		l, err := c.logins(ctx)
		return func() { r.Logins = l }, err
	})
	part("sessions", func() (func(), error) {
		s, err := c.sessions(ctx)
		return func() { r.Sessions = s }, err
	})
	part("accounts", func() (func(), error) {
		a, err := c.accounts(ctx)
		return func() { r.Accounts = a }, err
	})
	part("privileged", func() (func(), error) {
		p, err := c.privileged(ctx)
		return func() { r.Privileged = p }, err
	})
	part("protection", func() (func(), error) {
		p := c.protection(ctx)
		return func() { r.Protection = p }, nil
	})
	part("helper", func() (func(), error) {
		h := c.helper(ctx)
		return func() { r.Helper = h }, nil
	})
	wg.Wait()
	for _, a := range c.Addrs() {
		if a.Is4() && scopeOf(a) == "public" {
			r.PublicIP = true
		}
	}
	// The helper sees more than the agent.
	if st := r.Helper.Status; st != nil {
		if st.SSH != nil && r.SSH != nil {
			r.SSH.Config = st.SSH
			delete(r.Unknown, "ssh")
		}
		if st.Firewall != nil && st.Firewall.Enabled != nil {
			r.Firewall = st.Firewall
			delete(r.Unknown, "firewall")
		}
	}
	r.Opened = []Opened{}
	if c.Opened != nil {
		r.Opened = append(r.Opened, c.Opened()...)
	}
	r.CollectedAt = c.Now().UTC()
	return r
}

func (c *Collector) helper(ctx context.Context) Helper {
	res, err := c.Helper(ctx)
	switch {
	case errors.Is(err, helper.ErrNotInstalled):
		return Helper{}
	case err != nil:
		return Helper{Installed: true, Error: "The helper does not answer."}
	case !res.OK:
		return Helper{Installed: true, Error: res.Message}
	}
	return Helper{Installed: true, Status: res.Status}
}

func (c *Collector) ssh(ctx context.Context) (SSH, error) {
	config, binary := "/etc/ssh/sshd_config", []string{"/usr/sbin/sshd", "/usr/bin/sshd"}
	if c.Sys.OS() == "windows" {
		config, binary = `C:\ProgramData\ssh\sshd_config`, []string{`C:\Windows\System32\OpenSSH\sshd.exe`}
	}
	var s SSH
	for _, b := range binary {
		s.Installed = s.Installed || c.Sys.Exists(b)
	}
	if !s.Installed {
		return s, nil
	}
	parsed, err := sshconf.Parse(c.Sys, config)
	if err != nil {
		s.Running = c.Dial(ctx, 22)
		return s, errUnknown("Only the helper can read the SSH configuration here.")
	}
	e := parsed.Effective()
	s.Config = &e
	for _, p := range e.Ports {
		s.Running = s.Running || c.Dial(ctx, p)
	}
	return s, nil
}

// KeysFile is where sshd looks for the keys of the agent's account.
func KeysFile(home string) string { return filepath.Join(home, ".ssh", "authorized_keys") }

func (c *Collector) keys() ([]authkeys.Key, error) {
	raw, err := c.Sys.ReadFile(KeysFile(c.Home))
	if err != nil {
		if notExist(err) {
			return []authkeys.Key{}, nil
		}
		return nil, errUnknown("The authorized_keys file of this account cannot be read.")
	}
	return authkeys.Parse(string(raw)), nil
}

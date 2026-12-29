package security

import (
	"cmp"
	"fmt"
	"net/netip"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Severities, from bad to good to know.
const (
	Critical = "critical"
	High     = "high"
	Medium   = "medium"
	Low      = "low"
	Info     = "info"
)

var weight = map[string]int{Critical: 40, High: 20, Medium: 10, Low: 4, Info: 0}

// Finding is one thing that could be better, with what to do about it.
type Finding struct {
	ID       string `json:"id"`
	Area     string `json:"area"` // ssh, firewall, network, system or keys
	Severity string `json:"severity"`
	Title    string `json:"title"`
	Detail   string `json:"detail"`
	Advice   string `json:"advice"`
	// Fix is a change Orbit can make, where one exists.
	Fix *Change `json:"fix,omitempty"`
}

// Rating is a score with its reasons. Every point that is missing belongs to a
// finding, and what could not be checked is listed instead of guessed.
type Rating struct {
	Score     int       `json:"score"`
	Grade     string    `json:"grade"` // good, fair or at_risk
	Findings  []Finding `json:"findings"`
	Unchecked []string  `json:"unchecked"`
}

func ptr[T any](v T) *T { return &v }

type sensitive struct{ name, severity string }

// Services that should not be open to a whole network.
var sensitivePorts = map[int]sensitive{
	21: {"FTP", Medium}, 23: {"Telnet", High}, 111: {"RPC", Low}, 445: {"file sharing (SMB)", Low}, 548: {"file sharing (AFP)", Low},
	2049: {"file sharing (NFS)", Medium}, 2375: {"the Docker API without a password", Critical}, 3306: {"MySQL", Medium}, 3389: {"Remote Desktop", Medium},
	5432: {"PostgreSQL", Medium}, 5900: {"screen sharing (VNC)", Medium}, 6379: {"Redis", High}, 9200: {"Elasticsearch", High},
	11211: {"Memcached", High}, 11434: {"Ollama without a password", Medium}, 27017: {"MongoDB", High},
}

func exposed(p Port) bool { return p.Scope == "any" || p.Scope == "lan" || p.Scope == "public" }

// blocks reports whether the firewall keeps connections to a port out by default.
func (f *FirewallState) blocks(port int) bool {
	if f == nil || f.Enabled == nil || !*f.Enabled || f.Engine == "macos" || f.DefaultInbound != "deny" || !f.Complete {
		return false
	}
	for _, r := range f.Rules {
		if r.Action == "allow" && r.Protocol == "tcp" && port >= r.Port && port <= max(r.Port, r.PortEnd) && r.Interface != "tailscale0" && !tailnetOnly(r.Source) {
			return false
		}
	}
	for _, line := range f.Foreign {
		if mentions(line, port) {
			return false
		}
	}
	return true
}

func tailnetOnly(source string) bool {
	p, err := netip.ParsePrefix(source)
	return err == nil && p.Bits() >= 10 && netip.MustParsePrefix("100.64.0.0/10").Contains(p.Addr())
}

var numberRE = regexp.MustCompile(`\d+`)

func mentions(line string, port int) bool {
	low := strings.ToLower(line)
	if strings.HasPrefix(low, "deny") || strings.HasPrefix(low, "reject") || strings.Contains(low, " drop") {
		return false
	}
	return slices.Contains(numberRE.FindAllString(line, -1), strconv.Itoa(port)) || (port == 22 && strings.Contains(low, "ssh"))
}

var partNames = map[string]string{
	"ssh": "SSH settings", "keys": "SSH keys", "firewall": "Firewall", "ports": "Open ports", "tailscale": "Tailscale", "updates": "Updates",
	"logins": "Failed logins", "sessions": "Signed-in users", "accounts": "Accounts", "privileged": "Programs with full rights",
}

// Rate turns a report into findings and a score.
func Rate(r Report, now time.Time) Rating {
	out := Rating{Findings: []Finding{}, Unchecked: []string{}}
	add := func(f Finding) { out.Findings = append(out.Findings, f) }
	for part, why := range r.Unknown {
		if name := partNames[part]; name != "" {
			out.Unchecked = append(out.Unchecked, name+": "+why)
		}
	}
	slices.Sort(out.Unchecked)

	rateSSH(r, add)
	rateFirewall(r, add)
	ratePorts(r, add)
	rateSystem(r, now, add)

	score := 100
	critical := false
	for _, f := range out.Findings {
		score -= weight[f.Severity]
		critical = critical || f.Severity == Critical
	}
	out.Score = max(score, 0)
	switch {
	case critical || out.Score < 60:
		out.Grade = "at_risk"
	case out.Score < 85:
		out.Grade = "fair"
	default:
		out.Grade = "good"
	}
	slices.SortStableFunc(out.Findings, func(a, b Finding) int { return cmp.Compare(weight[b.Severity], weight[a.Severity]) })
	return out
}

func rateSSH(r Report, add func(Finding)) {
	if r.SSH != nil && r.SSH.Running && r.SSH.Config != nil {
		c := r.SSH.Config
		reachable := slices.ContainsFunc(r.Ports, func(p Port) bool {
			return slices.Contains(c.Ports, p.Port) && (p.Scope == "public" || p.Scope == "any" && r.PublicIP)
		})
		if c.PasswordAuth {
			f := Finding{ID: "ssh-password", Area: "ssh", Severity: High, Title: "SSH accepts passwords",
				Detail: "Anybody who can reach this device can try passwords until one fits.",
				Advice: "Add an SSH key, check that it works, then turn password login off.", Fix: &Change{SSH: &SSHSettings{PasswordAuth: ptr(false)}}}
			if reachable {
				f.Severity, f.Detail = Critical, "This device has a public address, so the whole internet can try passwords."
			}
			add(f)
		}
		if c.RootLogin == "yes" {
			add(Finding{ID: "ssh-root", Area: "ssh", Severity: High, Title: "The administrator can sign in over SSH with a password",
				Detail: "The account root exists on every system, so an attacker needs to guess only the password.",
				Advice: "Sign in with your own account and use sudo.", Fix: &Change{SSH: &SSHSettings{RootLogin: ptr("no")}}})
		}
		if c.MaxAuthTries > 6 {
			add(Finding{ID: "ssh-tries", Area: "ssh", Severity: Low, Title: "SSH allows many attempts per connection",
				Detail: fmt.Sprintf("%d attempts are allowed; the usual value is 6.", c.MaxAuthTries),
				Advice: "Lower the number of attempts.", Fix: &Change{SSH: &SSHSettings{MaxAuthTries: ptr(4)}}})
		}
		if c.X11Forwarding {
			add(Finding{ID: "ssh-x11", Area: "ssh", Severity: Low, Title: "SSH forwards graphical windows (X11)",
				Detail: "A device you connect to could then watch the keyboard of yours. Hardly anybody needs this.",
				Advice: "Turn X11 forwarding off.", Fix: &Change{SSH: &SSHSettings{X11Forwarding: ptr(false)}}})
		}
		if len(c.Overrides) > 0 {
			add(Finding{ID: "ssh-match", Area: "ssh", Severity: Info, Title: "Some SSH connections follow other rules",
				Detail: "Match blocks in the configuration change: " + strings.Join(c.Overrides, ", ") + ".",
				Advice: "Check them on the device; Orbit shows the general settings."})
		}
	}
	weak, unmanaged := []string{}, 0
	for _, k := range r.Keys {
		if k.Type == "ssh-dss" || (k.Type == "ssh-rsa" && k.Bits < 2048) {
			weak = append(weak, cmp.Or(k.Comment, k.Fingerprint))
		}
		if !k.Managed {
			unmanaged++
		}
	}
	if len(weak) > 0 {
		add(Finding{ID: "keys-weak", Area: "keys", Severity: Medium, Title: "An SSH key is too weak",
			Detail: "Outdated or short keys: " + strings.Join(weak, ", ") + ".", Advice: "Replace them with a new Ed25519 key."})
	}
	if unmanaged > 0 {
		add(Finding{ID: "keys-unmanaged", Area: "keys", Severity: Info, Title: plural(unmanaged, "SSH key was", "SSH keys were") + " added outside of Orbit",
			Detail: "They keep working and are never changed by Orbit.", Advice: "Check that you know each of them, and remove the others on the device."})
	}
}

func plural(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return strconv.Itoa(n) + " " + many
}

func rateFirewall(r Report, add func(Finding)) {
	f := r.Firewall
	if f == nil {
		if r.OS == "linux" && strings.Contains(r.Unknown["firewall"], "neither") {
			add(Finding{ID: "firewall-missing", Area: "firewall", Severity: Medium, Title: "No firewall found",
				Detail: "Orbit found neither ufw nor firewalld. Another firewall may be in place.", Advice: "Install ufw or firewalld if this device has none."})
		}
		return
	}
	switch {
	case f.Enabled != nil && !*f.Enabled:
		fix := &Change{Firewall: &FirewallSettings{Enabled: ptr(true)}}
		detail := "Every program that listens for connections can be reached from the network."
		severity := High
		if f.Engine == "macos" {
			severity = Medium
			detail = "Every program that accepts connections can be reached from networks you join, for example in a café."
		} else if slices.Contains(f.Features, "default") {
			fix.Firewall.DefaultInbound = "deny"
			if r.SSH != nil && r.SSH.Running && slices.Contains(f.Features, "rules") {
				rules := slices.Clone(f.Rules)
				for _, p := range sshPorts(r) {
					rules = append(rules, Rule{ID: "ssh-" + strconv.Itoa(p), Action: "allow", Protocol: "tcp", Port: p, Source: "100.64.0.0/10", Label: "SSH from Tailscale"})
				}
				fix.Firewall.Rules = &rules
			}
		}
		add(Finding{ID: "firewall-off", Area: "firewall", Severity: severity, Title: "The firewall is off", Detail: detail,
			Advice: "Turn it on and open only what you need.", Fix: fix})
	case f.DefaultInbound == "allow" && f.Engine != "macos":
		add(Finding{ID: "firewall-open", Area: "firewall", Severity: Medium, Title: "The firewall lets everything in by default",
			Detail: "It blocks only what a rule names.", Advice: "Block incoming connections by default and allow single ports.",
			Fix: &Change{Firewall: &FirewallSettings{DefaultInbound: "deny"}}})
	}
}

func sshPorts(r Report) []int {
	if r.SSH != nil && r.SSH.Config != nil && len(r.SSH.Config.Ports) > 0 {
		return r.SSH.Config.Ports
	}
	return []int{22}
}

func ratePorts(r Report, add func(Finding)) {
	done := map[int]bool{}
	for _, p := range r.Ports {
		s, known := sensitivePorts[p.Port]
		if !known || done[p.Port] || !exposed(p) || r.Firewall.blocks(p.Port) {
			continue
		}
		done[p.Port] = true
		where := "devices in your network can reach it"
		severity := s.severity
		if p.Scope == "public" || (p.Scope == "any" && r.PublicIP) {
			where = "the internet can reach it, unless your router blocks it"
			if severity != Low {
				severity = Critical
			}
		}
		add(Finding{ID: "port-" + strconv.Itoa(p.Port), Area: "network", Severity: severity, Title: "Port " + strconv.Itoa(p.Port) + " is open: " + s.name,
			Detail: "It listens on all adapters, so " + where + ".",
			Advice: "Let the program listen on 127.0.0.1 or the Tailscale address only, or block the port in the firewall."})
	}
	for _, o := range r.Opened {
		at := strconv.Itoa(o.Port) + "/" + o.Protocol
		f := Finding{ID: "app-port-" + strconv.Itoa(o.Port) + "-" + o.Protocol, Area: "network", Severity: Low, Title: o.Name + " is open to your home network",
			Detail: "Every device in the same network can reach port " + at + ".", Advice: "If only you use it, choose “Tailnet” for it on the page of the application."}
		if o.Reach == "public" {
			f.Severity, f.Title = Medium, o.Name+" is open to everybody"
			f.Detail = "Port " + at + " answers to every address, also from the internet if the router passes it on."
		}
		add(f)
	}
	t := r.Tailscale
	if t == nil || !t.Installed {
		return
	}
	for _, f := range t.Funnel {
		add(Finding{ID: "funnel", Area: "network", Severity: Medium, Title: "Tailscale Funnel is on",
			Detail: "The whole internet can reach " + f + " on this device.", Advice: "If nobody outside needs it, turn it off with: tailscale funnel reset"})
	}
	if t.State != "" && t.State != "Running" {
		add(Finding{ID: "tailscale-off", Area: "network", Severity: Low, Title: "Tailscale is not connected", Detail: "Its state is " + t.State + ".", Advice: "Sign in to Tailscale on the device."})
	}
}

func rateSystem(r Report, now time.Time, add func(Finding)) {
	if t := r.Tailscale; t != nil && t.KeyExpiry != nil {
		if left := t.KeyExpiry.Sub(now); left < 14*24*time.Hour {
			title := "The Tailscale sign-in ends soon"
			if left < 0 {
				title = "The Tailscale sign-in has ended"
			}
			add(Finding{ID: "tailscale-expiry", Area: "network", Severity: Low, Title: title, Detail: "It is valid until " + t.KeyExpiry.Format("2 Jan 2006") + ". Afterwards the device drops out of your network.",
				Advice: "Sign in again on the device, or turn key expiry off for it in the Tailscale console."})
		}
	}
	if u := r.Updates; u != nil {
		switch {
		case u.Security != nil && *u.Security > 0:
			detail := "Waiting: " + strings.Join(u.Items[:min(5, len(u.Items))], ", ")
			if len(u.Items) == 0 {
				detail = "They close known holes"
			}
			add(Finding{ID: "updates-security", Area: "system", Severity: High, Title: plural(*u.Security, "security update is", "security updates are") + " waiting", Detail: detail + ".", Advice: "Install the updates on the device."})
		case u.Security == nil && u.Total > 0:
			add(Finding{ID: "updates", Area: "system", Severity: Medium, Title: plural(u.Total, "update is", "updates are") + " waiting",
				Detail: strings.Join(u.Items[:min(5, len(u.Items))], ", ") + ". The system does not say whether they fix security holes.", Advice: "Install the updates on the device."})
		}
		if u.Reboot {
			add(Finding{ID: "reboot", Area: "system", Severity: Low, Title: "A restart is needed", Detail: "Installed updates take effect only after a restart.", Advice: "Restart the device when it suits you."})
		}
		if u.Automatic != nil && !*u.Automatic {
			add(Finding{ID: "updates-manual", Area: "system", Severity: Low, Title: "Security updates are not installed automatically", Detail: "They wait until somebody installs them.", Advice: "Turn automatic security updates on in the system settings."})
		}
		if u.CheckedAt != nil && now.Sub(*u.CheckedAt) > 14*24*time.Hour {
			add(Finding{ID: "updates-stale", Area: "system", Severity: Low, Title: "The device has not looked for updates in a while", Detail: "The last search was on " + u.CheckedAt.Format("2 Jan 2006") + ".", Advice: "Search for updates on the device."})
		}
	}
	if l := r.Logins; l != nil && l.Failed >= 20 {
		severity := Low
		if l.Failed >= 100 {
			severity = Medium
		}
		detail := fmt.Sprintf("%d attempts in the last 24 hours", l.Failed)
		if len(l.Sources) > 0 {
			detail += fmt.Sprintf(", most of them from %s", l.Sources[0].Address)
		}
		add(Finding{ID: "logins", Area: "system", Severity: severity, Title: "Many failed SSH logins", Detail: detail + ".", Advice: "Allow SSH only from your Tailscale network, and only with keys."})
	}
	p := r.Protection
	name := map[string][2]string{
		"darwin":  {"System Integrity Protection is off", "Gatekeeper is off"},
		"windows": {"User Account Control is off", "Real-time virus protection is off"},
		"linux":   {"AppArmor or SELinux is off", ""},
	}[r.OS]
	if p.SystemIntegrity != nil && !*p.SystemIntegrity && name[0] != "" {
		sev := High
		if r.OS == "linux" {
			sev = Low
		}
		add(Finding{ID: "integrity", Area: "system", Severity: sev, Title: name[0], Detail: "It limits what a harmful program can change.", Advice: "Turn it on again in the system settings."})
	}
	if p.ProgramCheck != nil && !*p.ProgramCheck && name[1] != "" {
		add(Finding{ID: "programs", Area: "system", Severity: High, Title: name[1], Detail: "Harmful programs are not stopped when they start.", Advice: "Turn it on again. If another antivirus is in place, this is fine."})
	}
	if p.DiskEncryption != nil && !*p.DiskEncryption {
		add(Finding{ID: "disk", Area: "system", Severity: Medium, Title: "The disk is not encrypted", Detail: "Whoever takes the device or its disk can read everything on it.",
			Advice: map[string]string{"darwin": "Turn FileVault on.", "windows": "Turn BitLocker or device encryption on."}[r.OS] + map[bool]string{true: "Encryption is usually set up when Linux is installed.", false: ""}[r.OS == "linux"]})
	}
	if p.SecureBoot != nil && !*p.SecureBoot {
		add(Finding{ID: "secure-boot", Area: "system", Severity: Low, Title: "Secure Boot is off", Detail: "The device does not check what it starts.", Advice: "Turn it on in the firmware, if your system supports it."})
	}
}

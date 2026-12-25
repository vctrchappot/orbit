package posture

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"net/netip"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

func ptr[T any](v T) *T { return &v }

func notExist(err error) bool { return errors.Is(err, fs.ErrNotExist) }

func (c *Collector) powershell(ctx context.Context, script string, v any) error {
	out, err := c.Sys.Run(ctx, "powershell.exe", "-NoProfile", "-NonInteractive", "-Command",
		"$ErrorActionPreference='Stop'; [Console]::OutputEncoding=[Text.Encoding]::UTF8; "+script)
	if err != nil {
		return err
	}
	return json.Unmarshal([]byte(strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(out), "\ufeff"))), v)
}

// ---------- ports ----------

var (
	tailnet4 = netip.MustParsePrefix("100.64.0.0/10")
	tailnet6 = netip.MustParsePrefix("fd7a:115c:a1e0::/48")
)

func scopeOf(a netip.Addr) string {
	a = a.Unmap()
	switch {
	case a.IsUnspecified():
		return "any"
	case a.IsLoopback():
		return "loopback"
	case tailnet4.Contains(a) || tailnet6.Contains(a):
		return "tailnet"
	case a.IsPrivate() || a.IsLinkLocalUnicast():
		return "lan"
	}
	return "public"
}

// newPort reads "address<sep>port", where the address may be * or carry a zone.
func newPort(raw, sep, process string) (Port, bool) {
	i := strings.LastIndex(raw, sep)
	if i < 0 {
		return Port{}, false
	}
	n, err := strconv.Atoi(raw[i+len(sep):])
	if err != nil || n < 1 || n > 65535 {
		return Port{}, false
	}
	address := strings.Trim(raw[:i], "[]")
	address, _, _ = strings.Cut(address, "%")
	if address == "*" || address == "" {
		return Port{Port: n, Address: "*", Scope: "any", Process: process}, true
	}
	a, err := netip.ParseAddr(address)
	if err != nil {
		return Port{}, false
	}
	p := Port{Port: n, Address: a.String(), Scope: scopeOf(a), Process: process}
	if p.Scope == "any" {
		p.Address = "*"
	}
	return p, true
}

// tidy sorts ports and shows one entry where IPv4 and IPv6 say the same.
func tidy(ports []Port) []Port {
	slices.SortFunc(ports, func(a, b Port) int {
		return cmp.Or(cmp.Compare(a.Port, b.Port), cmp.Compare(a.Scope, b.Scope), cmp.Compare(b.Process, a.Process), cmp.Compare(a.Address, b.Address))
	})
	ports = slices.CompactFunc(ports, func(a, b Port) bool {
		return a.Port == b.Port && a.Scope == b.Scope && (a.Process == b.Process || a.Process == "" || b.Process == "")
	})
	if len(ports) > 300 {
		ports = ports[:300]
	}
	return ports
}

var ssProcess = regexp.MustCompile(`\(\("([^"]+)"`)

func parseSS(out string) []Port {
	ports := []Port{}
	for _, line := range strings.Split(out, "\n") {
		f := strings.Fields(line)
		if len(f) < 5 || f[0] != "LISTEN" {
			continue
		}
		name := ""
		if m := ssProcess.FindStringSubmatch(line); m != nil {
			name = m[1]
		}
		if p, ok := newPort(f[3], ":", name); ok {
			ports = append(ports, p)
		}
	}
	return ports
}

func parseNetstat(out string, names map[int]string) []Port {
	ports := []Port{}
	for _, line := range strings.Split(out, "\n") {
		f := strings.Fields(line)
		if len(f) < 6 || !strings.HasPrefix(f[0], "tcp") || f[5] != "LISTEN" {
			continue
		}
		if p, ok := newPort(f[3], ".", ""); ok {
			p.Process = names[p.Port]
			ports = append(ports, p)
		}
	}
	return ports
}

// parseLsof reads -F cn output: c is the program, n an address it listens on.
func parseLsof(out string) map[int]string {
	names, name := map[int]string{}, ""
	for _, line := range strings.Split(out, "\n") {
		if line == "" {
			continue
		}
		switch line[0] {
		case 'c':
			name = strings.ReplaceAll(line[1:], `\x20`, " ")
		case 'n':
			if i := strings.LastIndex(line, ":"); i > 0 {
				if n, err := strconv.Atoi(line[i+1:]); err == nil {
					names[n] = name
				}
			}
		}
	}
	return names
}

func (c *Collector) ports(ctx context.Context) ([]Port, error) {
	switch c.Sys.OS() {
	case "linux":
		out, err := c.Sys.Run(ctx, "ss", "-Hltnp")
		if err != nil {
			return []Port{}, err
		}
		return tidy(parseSS(out)), nil
	case "darwin":
		// Not "-p tcp": macOS 27 then prints nothing for some callers.
		out, err := c.Sys.Run(ctx, "/usr/sbin/netstat", "-an")
		if err != nil {
			return []Port{}, err
		}
		if !strings.Contains(out, "LISTEN") {
			return []Port{}, errUnknown("macOS did not tell which ports are open.")
		}
		owned, _ := c.Sys.Run(ctx, "/usr/sbin/lsof", "-nP", "-iTCP", "-sTCP:LISTEN", "-Fcn") // own programs only
		return tidy(parseNetstat(out, parseLsof(owned))), nil
	case "windows":
		var rows []struct {
			Address, Name string
			Port          int
		}
		err := c.powershell(ctx, `$n=@{}; Get-Process | ForEach-Object { $n[[int]$_.Id]=$_.ProcessName }; ConvertTo-Json -Compress @(Get-NetTCPConnection -State Listen | ForEach-Object { [pscustomobject]@{address=$_.LocalAddress;port=[int]$_.LocalPort;name=[string]$n[[int]$_.OwningProcess]} })`, &rows)
		if err != nil {
			return []Port{}, err
		}
		ports := []Port{}
		for _, r := range rows {
			if p, ok := newPort(r.Address+"|"+strconv.Itoa(r.Port), "|", r.Name); ok {
				ports = append(ports, p)
			}
		}
		return tidy(ports), nil
	}
	return []Port{}, errors.ErrUnsupported
}

// ---------- updates ----------

var aptInst = regexp.MustCompile(`^Inst (\S+) .*\(([^)]*)\)?`)

func parseApt(out string) (total, security int, items []string) {
	items = []string{}
	for _, line := range strings.Split(out, "\n") {
		m := aptInst.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		total++
		if strings.Contains(strings.ToLower(m[2]), "-security") {
			security++
			items = append(items, m[1])
		}
	}
	return total, security, items
}

var (
	macUpdate = regexp.MustCompile(`"Display Name" = "?([^";]+)"?;`)
	macDate   = regexp.MustCompile(`LastFullSuccessfulDate = "([^"]+)"`)
	macAuto   = regexp.MustCompile(`CriticalUpdateInstall = (\d)`)
)

func parseMacUpdates(out string) *Updates {
	u := &Updates{Items: []string{}}
	for _, m := range macUpdate.FindAllStringSubmatch(out, 50) {
		u.Items = append(u.Items, strings.TrimSpace(strings.ReplaceAll(m[1], `\\U00a0`, " ")))
	}
	u.Total = len(u.Items)
	if m := macDate.FindStringSubmatch(out); m != nil {
		if t, err := time.Parse("2006-01-02 15:04:05 -0700", m[1]); err == nil {
			u.CheckedAt = ptr(t.UTC())
		}
	}
	if m := macAuto.FindStringSubmatch(out); m != nil {
		u.Automatic = ptr(m[1] == "1")
	}
	return u
}

var dnfAdvisory = regexp.MustCompile(`^(?:FEDORA|RHSA|RLSA|ALSA|ELSA)\S*\s+\S+\s+(\S+)`)

func capped(items []string) []string {
	slices.Sort(items)
	items = slices.Compact(items)
	return items[:min(len(items), 30)]
}

func (c *Collector) updates(ctx context.Context) (*Updates, error) {
	switch c.Sys.OS() {
	case "darwin":
		out, err := c.Sys.Run(ctx, "/usr/bin/defaults", "read", "/Library/Preferences/com.apple.SoftwareUpdate")
		if err != nil {
			return nil, err
		}
		return parseMacUpdates(out), nil
	case "windows":
		// The search is offline: it reads what Windows itself has found.
		var v struct {
			Items    []struct{ Title, Severity string }
			Reboot   bool
			Checked  string
			Security int
		}
		err := c.powershell(ctx, `$s=(New-Object -ComObject Microsoft.Update.Session).CreateUpdateSearcher(); $s.Online=$false; $r=$s.Search("IsInstalled=0 and IsHidden=0"); $i=@($r.Updates | ForEach-Object { [pscustomobject]@{title=[string]$_.Title;severity=[string]$_.MsrcSeverity;sec=[bool]($_.Categories | Where-Object { $_.CategoryID -eq '0fa1201d-4330-4fa8-8ae9-b877473b6441' })} }); $c=(New-Object -ComObject Microsoft.Update.AutoUpdate).Results.LastSearchSuccessDate; ConvertTo-Json -Depth 4 -Compress ([pscustomobject]@{items=$i;security=@($i | Where-Object { $_.sec }).Count;reboot=[bool](New-Object -ComObject Microsoft.Update.SystemInfo).RebootRequired;checked=$(if($c){([datetime]$c).ToString('yyyy-MM-ddTHH:mm:ssZ')}else{''})})`, &v)
		if err != nil {
			return nil, err
		}
		u := &Updates{Total: len(v.Items), Security: &v.Security, Reboot: v.Reboot, Items: []string{}}
		for _, i := range v.Items {
			u.Items = append(u.Items, i.Title)
		}
		u.Items = capped(u.Items)
		if t, err := time.Parse(time.RFC3339, v.Checked); err == nil {
			u.CheckedAt = &t
		}
		return u, nil
	}
	u := &Updates{Reboot: c.Sys.Exists("/var/run/reboot-required")}
	switch {
	case c.Sys.Exists("/usr/bin/apt-get"):
		out, err := c.Sys.Run(ctx, "/usr/bin/apt-get", "-s", "-o", "Debug::NoLocking=true", "dist-upgrade")
		if err != nil {
			return nil, err
		}
		total, security, items := parseApt(out)
		u.Total, u.Security, u.Items = total, &security, capped(items)
		// The answer is only as fresh as the last "apt update".
		stamp, _ := c.Sys.Run(ctx, "stat", "-c", "%Y", "/var/lib/apt/lists/partial", "/var/lib/apt/periodic/update-success-stamp")
		var newest int64
		for _, f := range strings.Fields(stamp) {
			n, _ := strconv.ParseInt(f, 10, 64)
			newest = max(newest, n)
		}
		if newest > 0 {
			u.CheckedAt = ptr(time.Unix(newest, 0).UTC())
		}
		raw, _ := c.Sys.ReadFile("/etc/apt/apt.conf.d/20auto-upgrades")
		u.Automatic = ptr(regexp.MustCompile(`(?m)^\s*APT::Periodic::Unattended-Upgrade\s+"[1-9]`).Match(raw))
		return u, nil
	case c.Sys.Exists("/usr/bin/dnf"):
		out, err := c.Sys.Run(ctx, "/usr/bin/dnf", "-q", "-C", "updateinfo", "list", "--security")
		if err != nil {
			return nil, errUnknown("dnf has no package list for this account yet.")
		}
		items := []string{}
		for _, line := range strings.Split(out, "\n") {
			if m := dnfAdvisory.FindStringSubmatch(strings.TrimSpace(line)); m != nil {
				items = append(items, m[1])
			}
		}
		slices.Sort(items)
		items = slices.Compact(items)
		u.Total, u.Security, u.Items = len(items), ptr(len(items)), capped(items)
		return u, nil
	}
	return nil, errUnknown("Orbit can read updates from apt and dnf only.")
}

// ---------- failed logins ----------

var (
	loginFailed = regexp.MustCompile(`Failed \S+ for (?:invalid user )?(\S*) from (\S+) port (\d+)`)
	loginClosed = regexp.MustCompile(`Connection (?:closed|reset) by (?:invalid|authenticating) user (\S*) (\S+) port (\d+)`)
)

func parseLogins(out string) *Logins {
	seen, counts := map[string]bool{}, map[LoginSource]int{}
	l := &Logins{Sources: []LoginSource{}}
	add := func(m []string) {
		l.Failed++
		counts[LoginSource{Address: m[2], User: m[1]}]++
	}
	lines := strings.Split(out, "\n")
	for _, line := range lines {
		if m := loginFailed.FindStringSubmatch(line); m != nil {
			seen[m[2]+" "+m[3]] = true
			add(m)
		}
	}
	// Where only keys are accepted nothing "fails": the visitor just leaves.
	for _, line := range lines {
		if m := loginClosed.FindStringSubmatch(line); m != nil && !seen[m[2]+" "+m[3]] {
			add(m)
		}
	}
	for s, n := range counts {
		s.Count = n
		l.Sources = append(l.Sources, s)
	}
	slices.SortFunc(l.Sources, func(a, b LoginSource) int {
		return cmp.Or(cmp.Compare(b.Count, a.Count), cmp.Compare(a.Address, b.Address), cmp.Compare(a.User, b.User))
	})
	l.Sources = l.Sources[:min(len(l.Sources), 10)]
	return l
}

func (c *Collector) logins(ctx context.Context) (*Logins, error) {
	switch c.Sys.OS() {
	case "linux":
		if !c.Sys.Exists("/usr/sbin/sshd") {
			return &Logins{Sources: []LoginSource{}}, nil
		}
		// Without one of these groups the journal shows an empty list, not an error.
		groups, err := c.Sys.Run(ctx, "id", "-Gn")
		if err != nil || !slices.ContainsFunc(strings.Fields(groups), func(g string) bool {
			return g == "adm" || g == "systemd-journal" || g == "wheel" || g == "root"
		}) {
			return nil, errUnknown("This account may not read the system journal. An administrator can add it to the group systemd-journal.")
		}
		out, err := c.Sys.Run(ctx, "journalctl", "-q", "--no-pager", "-o", "cat", "--since", "-24h", "-n", "50000", "_COMM=sshd", "+", "_COMM=sshd-session")
		if err != nil {
			return nil, err
		}
		return parseLogins(out), nil
	case "darwin":
		if !c.Dial(ctx, 22) {
			return &Logins{Sources: []LoginSource{}}, nil // Remote Login is off
		}
		out, err := c.Sys.Run(ctx, "/usr/bin/log", "show", "--last", "1d", "--style", "compact", "--predicate", `process == "sshd" OR process == "sshd-session"`)
		if err != nil {
			return nil, err
		}
		return parseLogins(out), nil
	case "windows":
		if !c.Sys.Exists(`C:\Windows\System32\OpenSSH\sshd.exe`) {
			return &Logins{Sources: []LoginSource{}}, nil
		}
		var lines []string
		err := c.powershell(ctx, `ConvertTo-Json -Compress @(Get-WinEvent -FilterHashtable @{LogName='OpenSSH/Operational';StartTime=(Get-Date).AddDays(-1)} -MaxEvents 20000 -ErrorAction SilentlyContinue | ForEach-Object { [string]$_.Message })`, &lines)
		if err != nil {
			return nil, err
		}
		return parseLogins(strings.Join(lines, "\n")), nil
	}
	return nil, errors.ErrUnsupported
}

// ---------- sessions and accounts ----------

var whoFrom = regexp.MustCompile(`\(([^)]+)\)\s*$`)

func parseWho(out string) []Session {
	s := []Session{}
	for _, line := range strings.Split(out, "\n") {
		f := strings.Fields(line)
		if len(f) < 3 || len(s) == 50 {
			continue
		}
		from := ""
		if m := whoFrom.FindStringSubmatch(line); m != nil {
			from = m[1]
		}
		s = append(s, Session{User: f[0], Line: f[1], From: from})
	}
	return s
}

func (c *Collector) sessions(ctx context.Context) ([]Session, error) {
	if c.Sys.OS() != "windows" {
		out, err := c.Sys.Run(ctx, "who")
		return parseWho(out), err
	}
	var rows []struct{ User, Line string }
	// quser is missing on Home editions and exits with 1 when it has found somebody.
	err := c.powershell(ctx, `$r=@(); foreach($l in @(& "$env:SystemRoot\System32\quser.exe" 2>$null | Select-Object -Skip 1)) { $f=$l.TrimStart('>',' ') -split '\s+'; $r+=[pscustomobject]@{user=$f[0];line=$(if($f[1] -match '^\d+$'){'disconnected'}else{$f[1]})} }; if(-not $r.Count){ $u=(Get-CimInstance Win32_ComputerSystem).UserName; if($u){ $r+=[pscustomobject]@{user=$u;line='console'} } }; ConvertTo-Json -Compress @($r)`, &rows)
	s := []Session{}
	for _, r := range rows {
		s = append(s, Session{User: r.User, Line: r.Line})
	}
	return s, err
}

func parseAccounts(passwd, group string) []Account {
	admins := map[string]bool{}
	for _, line := range strings.Split(group, "\n") {
		f := strings.Split(line, ":")
		if len(f) == 4 && (f[0] == "sudo" || f[0] == "wheel" || f[0] == "admin") {
			for _, u := range strings.Split(strings.TrimSpace(f[3]), ",") {
				admins[u] = true
			}
		}
	}
	out := []Account{}
	for _, line := range strings.Split(passwd, "\n") {
		f := strings.Split(strings.TrimSpace(line), ":")
		if len(f) != 7 {
			continue
		}
		uid, err := strconv.Atoi(f[2])
		shell := path.Base(f[6])
		if err != nil || (uid != 0 && (uid < 1000 || uid == 65534)) || shell == "nologin" || shell == "false" {
			continue
		}
		out = append(out, Account{Name: f[0], Admin: uid == 0 || admins[f[0]]})
	}
	return out
}

func (c *Collector) accounts(ctx context.Context) ([]Account, error) {
	switch c.Sys.OS() {
	case "linux":
		passwd, err := c.Sys.ReadFile("/etc/passwd")
		if err != nil {
			return []Account{}, err
		}
		group, err := c.Sys.ReadFile("/etc/group")
		return parseAccounts(string(passwd), string(group)), err
	case "darwin":
		users, err := c.Sys.Run(ctx, "/usr/bin/dscl", ".", "-list", "/Users", "UniqueID")
		if err != nil {
			return []Account{}, err
		}
		members, err := c.Sys.Run(ctx, "/usr/bin/dscl", ".", "-read", "/Groups/admin", "GroupMembership")
		admins := strings.Fields(strings.TrimPrefix(members, "GroupMembership:"))
		out := []Account{}
		for _, line := range strings.Split(users, "\n") {
			f := strings.Fields(line)
			if len(f) != 2 || strings.HasPrefix(f[0], "_") {
				continue
			}
			if uid, _ := strconv.Atoi(f[1]); uid >= 500 {
				out = append(out, Account{Name: f[0], Admin: slices.Contains(admins, f[0])})
			}
		}
		return out, err
	case "windows":
		var rows []Account
		err := c.powershell(ctx, `$a=@{}; Get-LocalGroupMember -SID S-1-5-32-544 -ErrorAction SilentlyContinue | ForEach-Object { $a[[string]$_.SID]=1 }; ConvertTo-Json -Compress @(Get-LocalUser | Where-Object Enabled | ForEach-Object { [pscustomobject]@{name=$_.Name;admin=$a.ContainsKey([string]$_.SID)} })`, &rows)
		if rows == nil {
			rows = []Account{}
		}
		return rows, err
	}
	return []Account{}, errors.ErrUnsupported
}

// ---------- programs with full rights ----------

var systemDirs = map[string][]string{
	"linux":  {"/usr/bin/", "/usr/sbin/", "/usr/lib/", "/usr/lib64/", "/usr/libexec/", "/bin/", "/sbin/", "/lib/", "/lib64/"},
	"darwin": {"/System/", "/usr/bin/", "/usr/sbin/", "/usr/libexec/", "/usr/lib/", "/bin/", "/sbin/", "/Library/Apple/"},
}

func parsePrivileged(out, goos string) *Privileged {
	p := &Privileged{Other: []string{}}
	for _, line := range strings.Split(out, "\n") {
		f := strings.Fields(line)
		if len(f) < 4 || f[2] != "0" || f[1] == "2" || f[0] == "2" { // pid 2 is Linux' kernel
			continue
		}
		p.Total++
		// macOS prints the program only, and its path may hold spaces.
		program := f[3]
		if goos == "darwin" {
			program = strings.Join(f[3:], " ")
		}
		if !strings.HasPrefix(program, "/") || slices.ContainsFunc(systemDirs[goos], func(d string) bool { return strings.HasPrefix(program, d) }) {
			continue
		}
		p.Other = append(p.Other, program)
	}
	p.Other = capped(p.Other)
	return p
}

func (c *Collector) privileged(ctx context.Context) (*Privileged, error) {
	switch c.Sys.OS() {
	case "linux":
		out, err := c.Sys.Run(ctx, "ps", "-axo", "pid=,ppid=,uid=,args=")
		if err != nil {
			return nil, err
		}
		return parsePrivileged(out, "linux"), nil
	case "darwin":
		out, err := c.Sys.Run(ctx, "/bin/ps", "-axo", "pid=,ppid=,uid=,comm=")
		if err != nil {
			return nil, err
		}
		return parsePrivileged(out, "darwin"), nil
	case "windows":
		var v struct {
			Total int
			Other []string
		}
		err := c.powershell(ctx, `$s=@(Get-CimInstance Win32_Service -Filter "State='Running' AND StartName='LocalSystem'"); ConvertTo-Json -Compress ([pscustomobject]@{total=$s.Count;other=@($s | Where-Object { $_.PathName -notmatch '^"?C:\\Windows\\' } | ForEach-Object { [string]$_.DisplayName })})`, &v)
		if err != nil {
			return nil, err
		}
		return &Privileged{Total: v.Total, Other: capped(v.Other)}, nil
	}
	return nil, errors.ErrUnsupported
}

// ---------- protection of the system itself ----------

func (c *Collector) says(ctx context.Context, yes, no string, name string, args ...string) *bool {
	out, _ := c.Sys.Run(ctx, name, args...)
	low := strings.ToLower(out)
	switch {
	case strings.Contains(low, no):
		return ptr(false)
	case strings.Contains(low, yes):
		return ptr(true)
	}
	return nil
}

func (c *Collector) protection(ctx context.Context) Protection {
	var p Protection
	switch c.Sys.OS() {
	case "darwin":
		p.DiskEncryption = c.says(ctx, "filevault is on", "filevault is off", "/usr/bin/fdesetup", "status")
		p.SystemIntegrity = c.says(ctx, "status: enabled", "status: disabled", "/usr/bin/csrutil", "status")
		p.ProgramCheck = c.says(ctx, "assessments enabled", "assessments disabled", "/usr/sbin/spctl", "--status")
	case "linux":
		if source, err := c.Sys.Run(ctx, "findmnt", "-nvo", "SOURCE", "/"); err == nil && strings.HasPrefix(source, "/dev/") {
			if out, err := c.Sys.Run(ctx, "lsblk", "-srno", "TYPE", strings.TrimSpace(source)); err == nil {
				p.DiskEncryption = ptr(slices.Contains(strings.Fields(out), "crypt"))
			}
		}
		if raw, err := c.Sys.ReadFile("/sys/firmware/efi/efivars/SecureBoot-8be4df61-93ca-11d2-aa0d-00e098032b8c"); err == nil && len(raw) == 5 {
			p.SecureBoot = ptr(raw[4] == 1)
		}
		if raw, err := c.Sys.ReadFile("/sys/module/apparmor/parameters/enabled"); err == nil {
			p.SystemIntegrity = ptr(strings.HasPrefix(string(raw), "Y"))
		} else if raw, err := c.Sys.ReadFile("/sys/fs/selinux/enforce"); err == nil {
			p.SystemIntegrity = ptr(strings.HasPrefix(string(raw), "1"))
		}
	case "windows":
		var v struct{ Disk, Boot, UAC, Defender *bool }
		if c.powershell(ctx, `$ErrorActionPreference='SilentlyContinue'; $d=(New-Object -ComObject Shell.Application).NameSpace('C:').Self.ExtendedProperty('System.Volume.BitLockerProtection'); $b=(Get-ItemProperty 'HKLM:\SYSTEM\CurrentControlSet\Control\SecureBoot\State').UEFISecureBootEnabled; $u=(Get-ItemProperty 'HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\Policies\System').EnableLUA; $m=(Get-MpComputerStatus).RealTimeProtectionEnabled; ConvertTo-Json -Compress ([pscustomobject]@{disk=$(if($d -eq $null){$null}else{$d -eq 1});boot=$(if($b -eq $null){$null}else{$b -eq 1});uac=$(if($u -eq $null){$null}else{$u -eq 1});defender=$m})`, &v) == nil {
			p = Protection{DiskEncryption: v.Disk, SecureBoot: v.Boot, SystemIntegrity: v.UAC, ProgramCheck: v.Defender}
		}
	}
	return p
}

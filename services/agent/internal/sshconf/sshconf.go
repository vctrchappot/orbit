// Package sshconf reads sshd_config the way sshd does and renders the settings
// Orbit manages. It is pure: files are reached through a small interface, so it
// is tested on every OS and shared by the agent (reading) and the helper.
package sshconf

import (
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Files is the part of the file system the parser needs.
type Files interface {
	ReadFile(path string) ([]byte, error)
	Glob(pattern string) ([]string, error)
}

// Managed settings. A nil field means "leave as it is".
type Settings struct {
	PasswordAuth  *bool     `json:"password_auth,omitempty"`
	RootLogin     *string   `json:"root_login,omitempty"` // no, prohibit-password or yes
	PubkeyAuth    *bool     `json:"pubkey_auth,omitempty"`
	Ports         []int     `json:"ports,omitempty"`
	AllowUsers    *[]string `json:"allow_users,omitempty"` // empty means everybody
	MaxAuthTries  *int      `json:"max_auth_tries,omitempty"`
	X11Forwarding *bool     `json:"x11_forwarding,omitempty"`
}

// Effective is what sshd uses outside of Match blocks.
type Effective struct {
	PasswordAuth  bool     `json:"password_auth"` // by password or keyboard-interactive
	RootLogin     string   `json:"root_login"`
	PubkeyAuth    bool     `json:"pubkey_auth"`
	Ports         []int    `json:"ports"`
	AllowUsers    []string `json:"allow_users"`
	MaxAuthTries  int      `json:"max_auth_tries"`
	X11Forwarding bool     `json:"x11_forwarding"`
	// Overrides are managed settings that a Match block changes for some connections.
	Overrides []string `json:"overrides,omitempty"`
}

const (
	Begin  = "# BEGIN Orbit (managed, edit in the dashboard)"
	End    = "# END Orbit"
	DropIn = "00-orbit.conf"
)

var userRE = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9._-]{0,63}$`)

// Validate refuses anything that could smuggle in another directive.
func (s Settings) Validate() error {
	if s.RootLogin != nil && !slices.Contains([]string{"no", "prohibit-password", "yes"}, *s.RootLogin) {
		return fmt.Errorf("root_login must be no, prohibit-password or yes")
	}
	if len(s.Ports) > 4 {
		return fmt.Errorf("at most four ports are allowed")
	}
	for i, p := range s.Ports {
		if p < 1 || p > 65535 || slices.Contains(s.Ports[:i], p) {
			return fmt.Errorf("invalid or repeated port %d", p)
		}
	}
	if s.AllowUsers != nil {
		if len(*s.AllowUsers) > 50 {
			return fmt.Errorf("at most 50 users are allowed")
		}
		for _, u := range *s.AllowUsers {
			if !userRE.MatchString(u) {
				return fmt.Errorf("invalid user name %q", u)
			}
		}
	}
	if s.MaxAuthTries != nil && (*s.MaxAuthTries < 1 || *s.MaxAuthTries > 20) {
		return fmt.Errorf("max_auth_tries must be between 1 and 20")
	}
	return nil
}

func (s Settings) Empty() bool {
	return s.PasswordAuth == nil && s.RootLogin == nil && s.PubkeyAuth == nil && s.Ports == nil &&
		s.AllowUsers == nil && s.MaxAuthTries == nil && s.X11Forwarding == nil
}

// Merge returns s with every setting of next that is set.
func (s Settings) Merge(next Settings) Settings {
	if next.PasswordAuth != nil {
		s.PasswordAuth = next.PasswordAuth
	}
	if next.RootLogin != nil {
		s.RootLogin = next.RootLogin
	}
	if next.PubkeyAuth != nil {
		s.PubkeyAuth = next.PubkeyAuth
	}
	if next.Ports != nil {
		s.Ports = next.Ports
	}
	if next.AllowUsers != nil {
		s.AllowUsers = next.AllowUsers
	}
	if next.MaxAuthTries != nil {
		s.MaxAuthTries = next.MaxAuthTries
	}
	if next.X11Forwarding != nil {
		s.X11Forwarding = next.X11Forwarding
	}
	return s
}

func yesNo(b bool) string {
	if b {
		return "yes"
	}
	return "no"
}

// Render writes the directives in a fixed order.
func (s Settings) Render() string {
	var b strings.Builder
	line := func(key, value string) { fmt.Fprintf(&b, "%s %s\n", key, value) }
	for _, p := range s.Ports {
		line("Port", strconv.Itoa(p))
	}
	if s.PubkeyAuth != nil {
		line("PubkeyAuthentication", yesNo(*s.PubkeyAuth))
	}
	if s.PasswordAuth != nil {
		line("PasswordAuthentication", yesNo(*s.PasswordAuth))
		// With PAM this is a second way to sign in with the same password.
		line("KbdInteractiveAuthentication", yesNo(*s.PasswordAuth))
	}
	if s.RootLogin != nil {
		line("PermitRootLogin", *s.RootLogin)
	}
	if s.AllowUsers != nil && len(*s.AllowUsers) > 0 {
		line("AllowUsers", strings.Join(*s.AllowUsers, " "))
	}
	if s.MaxAuthTries != nil {
		line("MaxAuthTries", strconv.Itoa(*s.MaxAuthTries))
	}
	if s.X11Forwarding != nil {
		line("X11Forwarding", yesNo(*s.X11Forwarding))
	}
	return b.String()
}

// directive splits a line as sshd does: a keyword, then spaces or one "=".
func directive(line string) (key, value string) {
	line = strings.TrimSpace(line)
	if line == "" || strings.HasPrefix(line, "#") {
		return "", ""
	}
	i := strings.IndexAny(line, " \t=")
	if i < 0 {
		return strings.ToLower(line), ""
	}
	value = strings.TrimSpace(line[i:])
	value = strings.TrimSpace(strings.TrimPrefix(value, "="))
	return strings.ToLower(line[:i]), value
}

var managedKeys = map[string]bool{
	"port": true, "listenaddress": true, "pubkeyauthentication": true, "passwordauthentication": true, "kbdinteractiveauthentication": true,
	"challengeresponseauthentication": true, "permitrootlogin": true, "allowusers": true, "maxauthtries": true, "x11forwarding": true,
}

// Parsed is the result of walking the main file and its includes.
type Parsed struct {
	Values    map[string][]string // by lower-case keyword, in order of appearance
	Overrides []string
	Paths     []string
	// DropInFirst says that the include of sshd_config.d comes before any
	// managed keyword, so a drop-in there wins.
	DropInFirst bool
}

// Parse reads the configuration at path. Include is followed relative to its directory.
func Parse(files Files, path string) (Parsed, error) {
	p := Parsed{Values: map[string][]string{}}
	seenManaged := false
	var walk func(path string, depth int, inMatch bool) error
	walk = func(file string, depth int, inMatch bool) error {
		if depth > 16 {
			return fmt.Errorf("includes are nested too deeply")
		}
		raw, err := files.ReadFile(file)
		if err != nil {
			return err
		}
		p.Paths = append(p.Paths, file)
		for _, line := range strings.Split(string(raw), "\n") {
			key, value := directive(line)
			switch {
			case key == "":
			case key == "match":
				inMatch = !strings.EqualFold(value, "all")
			case key == "include":
				for _, pattern := range strings.Fields(value) {
					pattern = strings.Trim(pattern, `"`)
					pattern = strings.ReplaceAll(pattern, "__PROGRAMDATA__", filepath.Dir(filepath.Dir(path)))
					if !filepath.IsAbs(pattern) && !strings.HasPrefix(pattern, "/") {
						pattern = filepath.Join(filepath.Dir(path), pattern)
					}
					if depth == 0 && !inMatch && !seenManaged && strings.HasSuffix(filepath.ToSlash(filepath.Dir(pattern)), "sshd_config.d") {
						p.DropInFirst = true
					}
					matches, err := files.Glob(pattern)
					if err != nil {
						return err
					}
					slices.Sort(matches)
					for _, m := range matches {
						if err := walk(m, depth+1, inMatch); err != nil && !errors.Is(err, fs.ErrNotExist) {
							return err
						}
					}
				}
			case inMatch:
				if managedKeys[key] {
					p.Overrides = append(p.Overrides, key+" "+value)
				}
			default:
				seenManaged = seenManaged || managedKeys[key]
				p.Values[key] = append(p.Values[key], value)
			}
		}
		return nil
	}
	return p, walk(path, 0, false)
}

func (p Parsed) first(key, fallback string) string {
	if v := p.Values[key]; len(v) > 0 {
		return strings.ToLower(strings.TrimSpace(v[0]))
	}
	return fallback
}

// Effective applies sshd's rules: the first value wins, Port and AllowUsers add up.
func (p Parsed) Effective() Effective {
	kbd := p.first("kbdinteractiveauthentication", p.first("challengeresponseauthentication", "yes"))
	e := Effective{
		PasswordAuth:  p.first("passwordauthentication", "yes") == "yes" || (kbd == "yes" && p.first("usepam", "no") == "yes"),
		PubkeyAuth:    p.first("pubkeyauthentication", "yes") != "no",
		RootLogin:     p.first("permitrootlogin", "prohibit-password"),
		X11Forwarding: p.first("x11forwarding", "no") == "yes",
		MaxAuthTries:  6,
		AllowUsers:    []string{},
		Overrides:     p.Overrides,
	}
	if e.RootLogin == "without-password" || e.RootLogin == "forced-commands-only" {
		e.RootLogin = "prohibit-password"
	}
	if n, err := strconv.Atoi(p.first("maxauthtries", "6")); err == nil {
		e.MaxAuthTries = n
	}
	for _, v := range p.Values["port"] {
		if n, err := strconv.Atoi(v); err == nil && !slices.Contains(e.Ports, n) {
			e.Ports = append(e.Ports, n)
		}
	}
	// ListenAddress may carry its own port.
	for _, v := range p.Values["listenaddress"] {
		if i := strings.LastIndex(v, ":"); i >= 0 && (strings.Count(v, ":") == 1 || strings.Contains(v, "]:")) {
			if n, err := strconv.Atoi(strings.Fields(v[i+1:] + " ")[0]); err == nil && !slices.Contains(e.Ports, n) {
				e.Ports = append(e.Ports, n)
			}
		}
	}
	if len(e.Ports) == 0 {
		e.Ports = []int{22}
	}
	for _, v := range p.Values["allowusers"] {
		e.AllowUsers = append(e.AllowUsers, strings.Fields(v)...)
	}
	return e
}

// FromDump reads the output of `sshd -T`, the authority on what sshd uses.
func FromDump(out string) Effective {
	p := Parsed{Values: map[string][]string{}}
	for _, line := range strings.Split(out, "\n") {
		if key, value := directive(line); key != "" && key != "listenaddress" {
			p.Values[key] = append(p.Values[key], value)
		}
	}
	return p.Effective()
}

// Conflicts names the managed settings that did not take effect as wanted,
// because another line of the configuration also sets them.
func Conflicts(want Settings, got Effective) []string {
	var out []string
	add := func(ok bool, name string) {
		if !ok {
			out = append(out, name)
		}
	}
	if want.PasswordAuth != nil {
		add(*want.PasswordAuth == got.PasswordAuth, "PasswordAuthentication")
	}
	if want.RootLogin != nil {
		add(*want.RootLogin == got.RootLogin, "PermitRootLogin")
	}
	if want.PubkeyAuth != nil {
		add(*want.PubkeyAuth == got.PubkeyAuth, "PubkeyAuthentication")
	}
	if want.Ports != nil {
		add(sameSet(want.Ports, got.Ports), "Port")
	}
	if want.AllowUsers != nil {
		add(sameSet(*want.AllowUsers, got.AllowUsers), "AllowUsers")
	}
	if want.MaxAuthTries != nil {
		add(*want.MaxAuthTries == got.MaxAuthTries, "MaxAuthTries")
	}
	if want.X11Forwarding != nil {
		add(*want.X11Forwarding == got.X11Forwarding, "X11Forwarding")
	}
	return out
}

func sameSet[T int | string](a, b []T) bool {
	x, y := slices.Clone(a), slices.Clone(b)
	slices.Sort(x)
	slices.Sort(y)
	return slices.Equal(x, y)
}

// Managed reads back what an earlier change wrote.
func Managed(text string) Settings {
	p := Parsed{Values: map[string][]string{}}
	for _, line := range strings.Split(text, "\n") {
		if key, value := directive(line); key != "" {
			p.Values[key] = append(p.Values[key], value)
		}
	}
	var s Settings
	flag := func(key string) *bool {
		if len(p.Values[key]) == 0 {
			return nil
		}
		v := p.first(key, "") == "yes"
		return &v
	}
	s.PasswordAuth, s.PubkeyAuth, s.X11Forwarding = flag("passwordauthentication"), flag("pubkeyauthentication"), flag("x11forwarding")
	if len(p.Values["permitrootlogin"]) > 0 {
		v := p.first("permitrootlogin", "")
		s.RootLogin = &v
	}
	if n, err := strconv.Atoi(p.first("maxauthtries", "")); err == nil {
		s.MaxAuthTries = &n
	}
	for _, v := range p.Values["port"] {
		if n, err := strconv.Atoi(v); err == nil {
			s.Ports = append(s.Ports, n)
		}
	}
	if v := p.Values["allowusers"]; len(v) > 0 {
		users := strings.Fields(strings.Join(v, " "))
		s.AllowUsers = &users
	}
	return s
}

// SplitBlock separates Orbit's block at the top of a file from the rest.
func SplitBlock(text string) (block, rest string) {
	start := strings.Index(text, Begin)
	if start < 0 {
		return "", text
	}
	end := strings.Index(text[start:], End)
	if end < 0 {
		return "", text
	}
	end += start
	after := strings.TrimPrefix(strings.TrimPrefix(text[end+len(End):], "\r"), "\n")
	return strings.TrimPrefix(text[start+len(Begin):end], "\n"), text[:start] + after
}

// WithBlock puts Orbit's block first, where its values win.
func WithBlock(text string, s Settings) string {
	_, rest := SplitBlock(text)
	body := s.Render()
	if body == "" {
		return rest
	}
	return Begin + "\n" + body + End + "\n" + rest
}

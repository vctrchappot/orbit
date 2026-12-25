package sshconf

import (
	"io/fs"
	"path"
	"slices"
	"strings"
	"testing"
)

type mem map[string]string

func (m mem) ReadFile(p string) ([]byte, error) {
	if v, ok := m[p]; ok {
		return []byte(v), nil
	}
	return nil, &fs.PathError{Op: "open", Path: p, Err: fs.ErrNotExist}
}

func (m mem) Glob(pattern string) ([]string, error) {
	var out []string
	for p := range m {
		if ok, _ := path.Match(pattern, p); ok {
			out = append(out, p)
		}
	}
	return out, nil
}

func ptr[T any](v T) *T { return &v }

func TestEffectiveFollowsSshd(t *testing.T) {
	p, err := Parse(mem{
		"/etc/ssh/sshd_config": "Include /etc/ssh/sshd_config.d/*.conf\n#PermitRootLogin no\nPasswordAuthentication yes\nport 22\nPort=2222\nUsePAM yes\nAllowUsers ann\nAllowUsers bob\n" +
			"Match User guest\n  PasswordAuthentication yes\n  X11Forwarding yes\n",
		"/etc/ssh/sshd_config.d/50-cloud.conf": "PasswordAuthentication no\nKbdInteractiveAuthentication no\n",
		"/etc/ssh/sshd_config.d/ignored.txt":   "PermitRootLogin yes\n",
	}, "/etc/ssh/sshd_config")
	if err != nil {
		t.Fatal(err)
	}
	e := p.Effective()
	if e.PasswordAuth || e.RootLogin != "prohibit-password" || !e.PubkeyAuth || e.X11Forwarding || !p.DropInFirst {
		t.Fatalf("%+v first=%v", e, p.DropInFirst)
	}
	if !slices.Equal(e.Ports, []int{22, 2222}) || !slices.Equal(e.AllowUsers, []string{"ann", "bob"}) {
		t.Fatalf("%+v", e)
	}
	if len(e.Overrides) != 2 {
		t.Fatalf("overrides: %v", e.Overrides)
	}
}

// With PAM, keyboard-interactive asks for the same password.
func TestKeyboardInteractiveCountsAsPassword(t *testing.T) {
	p, _ := Parse(mem{"/s": "PasswordAuthentication no\nUsePAM yes\n"}, "/s")
	if !p.Effective().PasswordAuth {
		t.Fatal("password login through PAM was missed")
	}
}

func TestValidateRefusesInjection(t *testing.T) {
	for name, s := range map[string]Settings{
		"newline":   {AllowUsers: &[]string{"ann\nPermitRootLogin yes"}},
		"pattern":   {AllowUsers: &[]string{"*"}},
		"root":      {RootLogin: ptr("yes\nPort 1")},
		"port":      {Ports: []int{70000}},
		"twice":     {Ports: []int{22, 22}},
		"many":      {Ports: []int{1, 2, 3, 4, 5}},
		"tries":     {MaxAuthTries: ptr(0)},
		"withspace": {AllowUsers: &[]string{"ann bob"}},
	} {
		if s.Validate() == nil {
			t.Errorf("%s was accepted", name)
		}
	}
	if err := (Settings{AllowUsers: &[]string{"ann.b-c"}, Ports: []int{22}}).Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestRenderReadsBackAndMerges(t *testing.T) {
	s := Settings{PasswordAuth: ptr(false), RootLogin: ptr("no"), Ports: []int{2222}, AllowUsers: &[]string{"ann"}, MaxAuthTries: ptr(3), X11Forwarding: ptr(false), PubkeyAuth: ptr(true)}
	if got := Managed(s.Render()).Render(); got != s.Render() {
		t.Fatalf("%s\n!=\n%s", got, s.Render())
	}
	m := s.Merge(Settings{Ports: []int{22}, AllowUsers: &[]string{}})
	if out := m.Render(); strings.Contains(out, "AllowUsers") || !strings.Contains(out, "Port 22\n") || !strings.Contains(out, "PermitRootLogin no") {
		t.Fatal(out)
	}
}

func TestBlockIsReplacedAndRemoved(t *testing.T) {
	original := "Port 22\nMatch Group administrators\n  AuthorizedKeysFile x\n"
	one := WithBlock(original, Settings{PasswordAuth: ptr(false)})
	two := WithBlock(one, Settings{PasswordAuth: ptr(true)})
	if strings.Count(two, Begin) != 1 || !strings.HasPrefix(two, Begin) || !strings.Contains(two, "PasswordAuthentication yes") {
		t.Fatal(two)
	}
	if got := WithBlock(two, Settings{}); got != original {
		t.Fatalf("%q", got)
	}
}

func TestConflicts(t *testing.T) {
	got := FromDump("port 22\nport 2222\npasswordauthentication yes\nkbdinteractiveauthentication no\npermitrootlogin without-password\nmaxauthtries 6\nx11forwarding no\npubkeyauthentication yes\n")
	c := Conflicts(Settings{Ports: []int{2222}, PasswordAuth: ptr(false), RootLogin: ptr("prohibit-password")}, got)
	if !slices.Equal(c, []string{"PasswordAuthentication", "Port"}) {
		t.Fatal(c)
	}
}

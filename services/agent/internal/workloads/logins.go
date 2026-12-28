package workloads

// Logins for private registries. They stay in the account's home, in the file
// format that Podman reads, and are only ever sent to the registry they are for.

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"slices"
	"strings"
	"sync"
)

type logins struct {
	path string
	mu   sync.Mutex
}

type loginFile struct {
	Auths map[string]struct {
		Auth string `json:"auth"`
	} `json:"auths"`
}

func (l *logins) read() (f loginFile, err error) {
	raw, err := os.ReadFile(l.path)
	if err == nil {
		err = json.Unmarshal(raw, &f)
	} else if errors.Is(err, os.ErrNotExist) {
		err = nil
	}
	if err != nil {
		return f, errors.New("the saved registry logins are not readable")
	}
	if f.Auths == nil {
		f.Auths = map[string]struct {
			Auth string `json:"auth"`
		}{}
	}
	return f, nil
}

func (l *logins) change(do func(f loginFile)) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	f, err := l.read()
	if err != nil {
		return err
	}
	do(f)
	if err := writeJSON(l.path, f); err != nil { // only this account can read it
		return errors.New("the registry logins could not be saved")
	}
	return nil
}

func (l *logins) save(host, username, password string) error {
	return l.change(func(f loginFile) {
		entry := f.Auths[host]
		entry.Auth = base64.StdEncoding.EncodeToString([]byte(username + ":" + password))
		f.Auths[host] = entry
	})
}

func (l *logins) remove(host string) error {
	return l.change(func(f loginFile) { delete(f.Auths, host) })
}

func (l *logins) find(host string) (username, password string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	f, err := l.read()
	if err != nil {
		return "", ""
	}
	raw, err := base64.StdEncoding.DecodeString(f.Auths[host].Auth)
	if err != nil {
		return "", ""
	}
	username, password, _ = strings.Cut(string(raw), ":")
	return username, password
}

// list names the logins, without what they are.
func (l *logins) list() []Registry {
	l.mu.Lock()
	f, _ := l.read()
	l.mu.Unlock()
	out := []Registry{}
	for _, host := range slices.Sorted(maps.Keys(f.Auths)) {
		raw, _ := base64.StdEncoding.DecodeString(f.Auths[host].Auth)
		username, _, _ := strings.Cut(string(raw), ":")
		out = append(out, Registry{Host: host, Username: username})
	}
	return out
}

// SaveRegistry tries a login at its registry and then keeps it.
func (m *Manager) SaveRegistry(ctx context.Context, host, username, password string) error {
	host, ok := RegistryHost(host)
	if !ok {
		return errors.New("this is not the address of a registry on the internet, such as ghcr.io")
	}
	if !ValidLogin(username, password) {
		return errors.New("the user name or the password has characters that are not allowed")
	}
	info, err := m.engine.Info(ctx)
	if err != nil {
		return err
	}
	if !info.OwnImages {
		return errors.New("this device only runs the applications that come with Orbit")
	}
	r := m.registry()
	r.username, r.password = username, password
	if err := r.try(ctx, host); err != nil {
		return err
	}
	defer m.poke()
	return m.logins.save(host, username, password)
}

// DeleteRegistry forgets a login. What was downloaded with it goes on running.
func (m *Manager) DeleteRegistry(host string) error {
	defer m.poke()
	return m.logins.remove(host)
}

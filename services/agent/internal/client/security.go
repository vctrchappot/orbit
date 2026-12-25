package client

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/vctr/compute-hub/services/agent/internal/authkeys"
	"github.com/vctr/compute-hub/services/agent/internal/config"
	"github.com/vctr/compute-hub/services/agent/internal/helper"
	"github.com/vctr/compute-hub/services/agent/internal/host"
	"github.com/vctr/compute-hub/services/agent/internal/posture"
)

// security answers the security questions of the dashboard. The agent has no
// rights of its own here: it reports, keeps its user's own key block and passes
// signed commands on to the helper without being able to change them.
type security struct {
	cfg       config.Config
	logger    *slog.Logger
	collector *posture.Collector
	keysMu    sync.Mutex
	call      func(context.Context, helper.Request) (helper.Response, error)
}

func newSecurity(cfg config.Config, logger *slog.Logger) *security {
	return &security{cfg: cfg, logger: logger, collector: posture.New(),
		call: func(ctx context.Context, req helper.Request) (helper.Response, error) {
			return helper.Call(ctx, helper.DefaultDirs().Socket, req)
		}}
}

func (s *security) answer(ctx context.Context, kind string, params json.RawMessage) map[string]any {
	fail := func(err error) map[string]any { return map[string]any{"error": err.Error()} }
	switch kind {
	case "security":
		return map[string]any{"report": s.collector.Collect(ctx)}
	case "reach":
		if err := Reach(ctx, s.cfg.ServerURL); err != nil {
			return fail(err)
		}
		return map[string]any{"ok": true}
	case "helper_status":
		res, err := s.call(ctx, helper.Request{Op: "status"})
		if err != nil {
			return fail(err)
		}
		return map[string]any{"response": res}
	case "helper":
		var req struct {
			Envelope *helper.Envelope `json:"envelope"`
		}
		if json.Unmarshal(params, &req) != nil || req.Envelope == nil {
			return fail(errors.New("a signed command is required"))
		}
		res, err := s.call(ctx, helper.Request{Op: "command", Envelope: req.Envelope})
		if err != nil {
			return fail(err)
		}
		return map[string]any{"response": res}
	case "ssh_keys":
		var req struct {
			Grants []authkeys.Grant `json:"grants"`
		}
		if err := json.Unmarshal(params, &req); err != nil {
			return fail(errors.New("the key list is malformed"))
		}
		keys, err := s.syncKeys(req.Grants)
		if err != nil {
			s.logger.Warn("SSH keys were not updated", "error", err)
			return fail(err)
		}
		return map[string]any{"keys": keys, "user": s.collector.User}
	}
	return fail(errors.New("unknown request"))
}

// Reach opens a new connection to the control plane, because the existing one
// would survive a firewall that blocks the next.
func Reach(ctx context.Context, serverURL string) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(serverURL, "/")+"/healthz", nil)
	if err != nil {
		return err
	}
	client := &http.Client{Transport: &http.Transport{Proxy: http.ProxyFromEnvironment, DisableKeepAlives: true},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := client.Do(req)
	if err != nil {
		return errors.New("this device cannot reach Orbit with a new connection")
	}
	res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return errors.New("Orbit did not answer a new connection properly")
	}
	return nil
}

// syncKeys replaces Orbit's block in authorized_keys. Taking keys away works
// even after the owner withdrew the permission.
func (s *security) syncKeys(grants []authkeys.Grant) ([]authkeys.Key, error) {
	if len(grants) > 0 && !s.cfg.AllowSSHKeys {
		return nil, errors.New("SSH keys are not managed on this device; allow it there with: compute-hub-agent configure --allow-ssh-keys, then restart the agent")
	}
	if len(grants) > 100 {
		return nil, errors.New("at most 100 keys are allowed")
	}
	s.keysMu.Lock()
	defer s.keysMu.Unlock()
	if s.collector.Home == "" {
		return nil, errors.New("the home directory of this account is unknown")
	}
	path := posture.KeysFile(s.collector.Home)
	raw, err := s.collector.Sys.ReadFile(path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	next, err := authkeys.Update(string(raw), grants, s.collector.Now(), time.Local)
	if err != nil {
		return nil, err
	}
	if next != string(raw) {
		dir := filepath.Dir(path)
		if m, ok := s.collector.Sys.(host.Real); ok {
			if _, err := os.Stat(dir); errors.Is(err, fs.ErrNotExist) {
				if err := m.MkdirAll(dir); err != nil {
					return nil, err
				}
			}
		}
		// The file as it was before Orbit first touched it stays beside it. With
		// a block of Orbit's inside, it is not that file any more.
		untouched, _ := authkeys.Update(string(raw), nil, s.collector.Now(), time.Local)
		if first := path + ".before-orbit"; len(raw) > 0 && untouched == string(raw) && !s.collector.Sys.Exists(first) {
			if err := s.collector.Sys.WriteFile(first, raw, 0o600); err != nil {
				return nil, err
			}
		}
		if err := s.collector.Sys.WriteFile(path, []byte(next), 0o600); err != nil {
			return nil, err
		}
		s.logger.Info("updated Orbit's keys in authorized_keys", "keys", len(grants))
	}
	return authkeys.Parse(next), nil
}

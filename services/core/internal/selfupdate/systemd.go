package selfupdate

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os/exec"
	"strings"
	"time"
)

// Systemd controls the Orbit user services.
type Systemd struct {
	Units []string
	// URL is the local gateway, e.g. http://127.0.0.1:8443.
	URL string
}

func systemctl(ctx context.Context, args ...string) error {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	out, err := exec.CommandContext(ctx, "systemctl", append([]string{"--user"}, args...)...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("systemctl %s: %v: %s", args[0], err, strings.TrimSpace(string(out)))
	}
	return nil
}

func (s Systemd) Stop(ctx context.Context) error {
	return systemctl(ctx, append([]string{"stop"}, s.Units...)...)
}

func (s Systemd) Start(ctx context.Context) error {
	// A crash loop in a broken release must not block starting the restored one.
	_ = systemctl(ctx, append([]string{"reset-failed"}, s.Units...)...)
	return systemctl(ctx, append([]string{"start"}, s.Units...)...)
}

func (s Systemd) Healthy(ctx context.Context, version string) error {
	return WaitHealthy(ctx, s.URL, version, time.Minute)
}

// WaitHealthy requires the control plane to be ready with the expected version
// and the web app to answer, several times in a row.
func WaitHealthy(ctx context.Context, url, version string, timeout time.Duration) error {
	client := &http.Client{Timeout: 5 * time.Second}
	get := func(path string, body any) error {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, url+path, nil)
		if err != nil {
			return err
		}
		resp, err := client.Do(req)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return fmt.Errorf("%s answered %d", path, resp.StatusCode)
		}
		if body != nil {
			return json.NewDecoder(resp.Body).Decode(body)
		}
		return nil
	}
	check := func() error {
		var health struct {
			Version string `json:"version"`
		}
		if err := get("/healthz", &health); err != nil {
			return err
		}
		if health.Version != version {
			return fmt.Errorf("control plane reports %q, expected %q", health.Version, version)
		}
		if err := get("/readyz", nil); err != nil {
			return err
		}
		return get("/", nil)
	}

	deadline := time.Now().Add(timeout)
	good, last := 0, errors.New("no answer")
	for time.Now().Before(deadline) {
		if err := check(); err != nil {
			good, last = 0, err
		} else if good++; good >= 3 {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Second):
		}
	}
	return last
}

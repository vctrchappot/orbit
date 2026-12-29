package client

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/vctr/compute-hub/services/agent/internal/config"
	"github.com/vctr/compute-hub/services/agent/internal/workloads"
)

// carrier moves copies of workloads through core. The token is that of the
// workload account, and it goes to the configured server only.
type carrier struct {
	server, token string
	client        *http.Client
}

func newCarrier(cfg config.Config) *carrier {
	return &carrier{server: strings.TrimRight(cfg.ServerURL, "/"), token: cfg.AgentToken, client: &http.Client{
		// No limit for the whole: a world of many GB takes its time.
		Transport:     &http.Transport{Proxy: http.ProxyFromEnvironment, ResponseHeaderTimeout: 0, DisableKeepAlives: true, TLSHandshakeTimeout: 15 * time.Second},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

func (c *carrier) call(ctx context.Context, method, transfer, part string, body io.Reader) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, c.server+"/api/v1/agent/workloads/copies/"+url.PathEscape(transfer)+part, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Content-Type", "application/octet-stream")
	res, err := c.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("the connection to Orbit ended: %w", err)
	}
	if res.StatusCode/100 != 2 {
		defer res.Body.Close()
		var answer struct {
			Error struct {
				Code    string `json:"code"`
				Message string `json:"message"`
			} `json:"error"`
		}
		if json.NewDecoder(io.LimitReader(res.Body, 64<<10)).Decode(&answer) == nil && answer.Error.Message != "" {
			if res.StatusCode == http.StatusNotFound && answer.Error.Code == "not_found" {
				return nil, fmt.Errorf("%w: %s", workloads.ErrCopyUnknown, answer.Error.Message)
			}
			return nil, errors.New(answer.Error.Message)
		}
		return nil, fmt.Errorf("Orbit answered with status %d", res.StatusCode)
	}
	return res, nil
}

func (c *carrier) Send(ctx context.Context, transfer string, body io.Reader) error {
	res, err := c.call(ctx, http.MethodPut, transfer, "", body)
	if err == nil {
		res.Body.Close()
	}
	return err
}

func (c *carrier) Fetch(ctx context.Context, transfer string) (io.ReadCloser, error) {
	res, err := c.call(ctx, http.MethodGet, transfer, "", nil)
	if err != nil {
		return nil, err
	}
	return res.Body, nil
}

func (c *carrier) Tell(ctx context.Context, transfer, id, problem string) error {
	raw, err := json.Marshal(map[string]string{"id": id, "error": problem})
	if err != nil {
		return err
	}
	res, err := c.call(ctx, http.MethodPost, transfer, "/result", bytes.NewReader(raw))
	if err == nil {
		res.Body.Close()
	}
	return err
}

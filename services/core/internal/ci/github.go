// Package ci runs GitHub Actions jobs on the user's own devices: it watches the
// repository's queue, picks a device, wakes it if needed and starts a one-job
// runner there.
package ci

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

// GitHub is the small part of the REST API that scheduling needs. It only ever
// calls out; GitHub never has to reach the server.
type GitHub struct {
	API   string // defaults to https://api.github.com
	Repo  string
	Token string

	mu    sync.Mutex
	cache map[string]cached // by URL; a 304 does not count against the rate limit
}

type cached struct {
	etag string
	body []byte
}

var errGone = errors.New("not found on GitHub")

var httpClient = &http.Client{Timeout: 20 * time.Second}

// Job is a workflow job as GitHub describes it.
type Job struct {
	ID           int64     `json:"id"`
	RunID        int64     `json:"run_id"`
	Name         string    `json:"name"`
	WorkflowName string    `json:"workflow_name"`
	HeadBranch   string    `json:"head_branch"`
	HTMLURL      string    `json:"html_url"`
	Labels       []string  `json:"labels"`
	Status       string    `json:"status"`
	Conclusion   string    `json:"conclusion"`
	RunnerName   string    `json:"runner_name"`
	CreatedAt    time.Time `json:"created_at"`
}

func (g *GitHub) base() string {
	api := "https://api.github.com"
	if g.API != "" {
		api = strings.TrimRight(g.API, "/")
	}
	return api + "/repos/" + g.Repo
}

func (g *GitHub) do(ctx context.Context, method, path string, in, out any) error {
	target := g.base() + path
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, target, body)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("Authorization", "Bearer "+g.Token)
	req.Header.Set("User-Agent", "orbit")
	g.mu.Lock()
	prev, seen := g.cache[target]
	g.mu.Unlock()
	if method == http.MethodGet && seen {
		req.Header.Set("If-None-Match", prev.etag)
	}
	res, err := httpClient.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	data, err := io.ReadAll(io.LimitReader(res.Body, 8<<20))
	if err != nil {
		return err
	}
	switch {
	case res.StatusCode == http.StatusNotModified && seen:
		data = prev.body
	case res.StatusCode == http.StatusNotFound:
		return errGone
	case res.StatusCode >= 300:
		var e struct {
			Message string `json:"message"`
		}
		_ = json.Unmarshal(data, &e)
		return fmt.Errorf("GitHub %d: %s", res.StatusCode, e.Message)
	default:
		if tag := res.Header.Get("ETag"); method == http.MethodGet && tag != "" {
			g.mu.Lock()
			if g.cache == nil || len(g.cache) > 200 {
				g.cache = map[string]cached{}
			}
			g.cache[target] = cached{tag, data}
			g.mu.Unlock()
		}
	}
	if out == nil || len(data) == 0 {
		return nil
	}
	return json.Unmarshal(data, out)
}

// OpenJobs lists the jobs of runs that are waiting or running.
func (g *GitHub) OpenJobs(ctx context.Context) ([]Job, error) {
	runs := map[int64]bool{}
	var out []Job
	for _, status := range []string{"queued", "in_progress"} {
		var list struct {
			Runs []struct {
				ID int64 `json:"id"`
			} `json:"workflow_runs"`
		}
		if err := g.do(ctx, http.MethodGet, "/actions/runs?per_page=30&status="+url.QueryEscape(status), nil, &list); err != nil {
			return nil, err
		}
		for _, r := range list.Runs {
			if runs[r.ID] {
				continue
			}
			runs[r.ID] = true
			var jobs struct {
				Jobs []Job `json:"jobs"`
			}
			err := g.do(ctx, http.MethodGet, "/actions/runs/"+strconv.FormatInt(r.ID, 10)+"/jobs?filter=latest&per_page=100", nil, &jobs)
			if errors.Is(err, errGone) {
				continue
			}
			if err != nil {
				return nil, err
			}
			out = append(out, jobs.Jobs...)
		}
	}
	return out, nil
}

func (g *GitHub) Job(ctx context.Context, id int64) (Job, error) {
	var j Job
	err := g.do(ctx, http.MethodGet, "/actions/jobs/"+strconv.FormatInt(id, 10), nil, &j)
	return j, err
}

// NewRunner registers a runner that takes one job and then disappears. The
// returned configuration is a secret.
func (g *GitHub) NewRunner(ctx context.Context, name string, labels []string) (id int64, jitConfig string, err error) {
	var out struct {
		Runner struct {
			ID int64 `json:"id"`
		} `json:"runner"`
		Config string `json:"encoded_jit_config"`
	}
	err = g.do(ctx, http.MethodPost, "/actions/runners/generate-jitconfig",
		map[string]any{"name": name, "runner_group_id": 1, "labels": labels}, &out)
	if err == nil && out.Config == "" {
		err = errors.New("GitHub returned no runner configuration")
	}
	return out.Runner.ID, out.Config, err
}

// DeleteRunner removes a runner that never finished a job.
func (g *GitHub) DeleteRunner(ctx context.Context, id int64) error {
	err := g.do(ctx, http.MethodDelete, "/actions/runners/"+strconv.FormatInt(id, 10), nil, nil)
	if errors.Is(err, errGone) {
		return nil
	}
	return err
}

// Private reports whether the repository is private.
func (g *GitHub) Private(ctx context.Context) (bool, error) {
	var out struct {
		Private bool `json:"private"`
	}
	err := g.do(ctx, http.MethodGet, "", nil, &out)
	return out.Private, err
}

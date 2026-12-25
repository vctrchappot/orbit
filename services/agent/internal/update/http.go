package update

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// HTTPSource fetches releases from the control plane with the agent's token.
type HTTPSource struct {
	ServerURL string
	Token     string
	Helper    bool // the helper's release instead of the agent's
}

func (s HTTPSource) base() string {
	if s.Helper {
		return "/api/v1/agent/helper/"
	}
	return "/api/v1/agent/releases/"
}

func (s HTTPSource) get(ctx context.Context, path string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(s.ServerURL, "/")+path, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+s.Token)
	client := &http.Client{
		Timeout: 10 * time.Minute,
		// Never follow a redirect: it could carry the request somewhere else.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		return nil, fmt.Errorf("control plane answered %d for %s", resp.StatusCode, path)
	}
	return resp, nil
}

func (s HTTPSource) Manifest(ctx context.Context) ([]byte, string, error) {
	resp, err := s.get(ctx, s.base()+"manifest")
	if err != nil {
		return nil, "", err
	}
	defer resp.Body.Close()
	var body struct {
		Manifest  string `json:"manifest"`
		Signature string `json:"signature"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&body); err != nil {
		return nil, "", err
	}
	raw, err := base64.StdEncoding.DecodeString(body.Manifest)
	if err != nil {
		return nil, "", err
	}
	return raw, body.Signature, nil
}

func (s HTTPSource) Download(ctx context.Context, a Artifact, w io.Writer) error {
	resp, err := s.get(ctx, s.base()+"files/"+a.OS+"-"+a.Arch+"/"+a.Name)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, err = io.Copy(w, resp.Body)
	return err
}

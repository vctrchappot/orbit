package selfupdate

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// Source is the GitHub repository releases are fetched from. The token stays in
// a 0600 file next to the data, never in the database or in API responses.
type Source struct {
	Repo  string `json:"repo"`
	Token string `json:"token,omitempty"`
}

// DefaultRepo publishes Orbit's own releases. It is used until an admin chooses
// another repository or none. What gets installed is decided by the signature.
const DefaultRepo = "vctrchappot/orbit"

var repoRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]{0,38}/[A-Za-z0-9._-]{1,100}$`)

func sourcePath(dir string) string { return filepath.Join(dir, "source.json") }

// ReadSource returns the chosen repository, or the default one. Its Repo is
// empty when an admin turned the lookup off.
func ReadSource(dir string) Source {
	b, err := os.ReadFile(sourcePath(dir))
	if errors.Is(err, os.ErrNotExist) {
		return Source{Repo: DefaultRepo}
	}
	var s Source
	if err == nil {
		_ = json.Unmarshal(b, &s)
	}
	return s
}

// SaveSource stores the repository; an empty repo turns the lookup off and
// forgets the token.
func SaveSource(dir string, s Source) error {
	if s.Repo == "" {
		return writeJSONFile(sourcePath(dir), Source{})
	}
	if !repoRE.MatchString(s.Repo) {
		return errors.New("repository must look like owner/name")
	}
	return writeJSONFile(sourcePath(dir), s)
}

// GitHub reads published releases.
type GitHub struct {
	API    string // defaults to https://api.github.com
	Source Source
}

// Available is one published release that carries a server bundle for this machine.
type Available struct {
	Version     string    `json:"version"`
	Notes       string    `json:"notes"`
	PublishedAt time.Time `json:"published_at"`
	bundleURL   string
	descURL     string
}

func (g GitHub) api() string {
	if g.API != "" {
		return strings.TrimRight(g.API, "/")
	}
	return "https://api.github.com"
}

func (g GitHub) get(ctx context.Context, url, accept string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	// Asset URLs come from the API; never send the token anywhere else.
	if g.Source.Token != "" && strings.HasPrefix(url, g.api()+"/") {
		req.Header.Set("Authorization", "Bearer "+g.Source.Token)
	}
	req.Header.Set("Accept", accept)
	req.Header.Set("User-Agent", "orbit-updater")
	resp, err := (&http.Client{Timeout: 10 * time.Minute}).Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		switch resp.StatusCode {
		case http.StatusUnauthorized, http.StatusForbidden:
			return nil, errors.New("GitHub rejected the access token")
		case http.StatusNotFound:
			return nil, errors.New("repository not found (private repositories need a token with read access)")
		}
		return nil, fmt.Errorf("GitHub answered %d", resp.StatusCode)
	}
	return resp, nil
}

// List returns installable releases, newest first. Drafts and prereleases are skipped.
func (g GitHub) List(ctx context.Context) ([]Available, error) {
	if g.Source.Repo == "" {
		return nil, errors.New("no release repository is configured")
	}
	resp, err := g.get(ctx, g.api()+"/repos/"+g.Source.Repo+"/releases?per_page=15", "application/vnd.github+json")
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var releases []struct {
		Tag         string    `json:"tag_name"`
		Body        string    `json:"body"`
		Draft       bool      `json:"draft"`
		Prerelease  bool      `json:"prerelease"`
		PublishedAt time.Time `json:"published_at"`
		Assets      []struct {
			Name string `json:"name"`
			URL  string `json:"url"`
		} `json:"assets"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(&releases); err != nil {
		return nil, fmt.Errorf("read GitHub releases: %w", err)
	}
	out := []Available{}
	for _, r := range releases {
		a := Available{Version: strings.TrimPrefix(r.Tag, "v"), Notes: r.Body, PublishedAt: r.PublishedAt}
		if r.Draft || r.Prerelease || !versionRE.MatchString(a.Version) {
			continue
		}
		for _, asset := range r.Assets {
			switch asset.Name {
			case BundleName():
				a.bundleURL = asset.URL
			case DescriptorName():
				a.descURL = asset.URL
			}
		}
		if a.bundleURL != "" && a.descURL != "" {
			out = append(out, a)
		}
	}
	return out, nil
}

// Download fetches and stages one release.
func (g GitHub) Download(ctx context.Context, dir string, pub ed25519.PublicKey, version string) (Staged, error) {
	list, err := g.List(ctx)
	if err != nil {
		return Staged{}, err
	}
	for _, a := range list {
		if a.Version != version {
			continue
		}
		d, err := g.get(ctx, a.descURL, "application/octet-stream")
		if err != nil {
			return Staged{}, err
		}
		desc, err := io.ReadAll(io.LimitReader(d.Body, 1<<20))
		d.Body.Close()
		if err != nil {
			return Staged{}, err
		}
		b, err := g.get(ctx, a.bundleURL, "application/octet-stream")
		if err != nil {
			return Staged{}, err
		}
		defer b.Body.Close()
		st, err := Stage(dir, pub, desc, b.Body, "github")
		if err == nil && st.Manifest.Version != version {
			return Staged{}, fmt.Errorf("release %s contains a bundle for %s", version, st.Manifest.Version)
		}
		return st, err
	}
	return Staged{}, fmt.Errorf("release %s is not published", version)
}

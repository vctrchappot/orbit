package workloads

// Asking a registry about an image without downloading it, so that a person
// only has to type "nginx" and still gets a fixed version of it.

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
)

var (
	digestRE    = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
	challengeRE = regexp.MustCompile(`([a-z]+)="([^"]*)"`)
)

const manifestTypes = "application/vnd.oci.image.index.v1+json, application/vnd.docker.distribution.manifest.list.v2+json, " +
	"application/vnd.oci.image.manifest.v1+json, application/vnd.docker.distribution.manifest.v2+json"

type registry struct {
	client *http.Client
	arch   string
	token  string
	// username and password are for this registry only; empty for the public.
	username, password string
	basic              bool // the registry wants them with every request
}

func newRegistry() *registry {
	// The account's limits block the home network and the tailnet already. This
	// adds the device itself, where Orbit and other workloads listen.
	dialer := &net.Dialer{Timeout: 10 * time.Second, Control: func(_, address string, _ syscall.RawConn) error {
		a, err := netip.ParseAddrPort(address)
		if ip := a.Addr().Unmap(); err != nil || !ip.IsGlobalUnicast() || slices.ContainsFunc(private, func(p netip.Prefix) bool { return p.Contains(ip) }) {
			return errors.New("the registry is not on the internet")
		}
		return nil
	}}
	return &registry{arch: runtime.GOARCH, client: &http.Client{
		Timeout:   20 * time.Second,
		Transport: &http.Transport{DialContext: dialer.DialContext, TLSHandshakeTimeout: 10 * time.Second},
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if req.URL.Scheme != "https" || len(via) > 5 {
				return errors.New("the registry redirects to a place that is not allowed")
			}
			return nil
		},
	}}
}

// splitImage understands what people type: "nginx", "grafana/grafana:12",
// "ghcr.io/owner/app@sha256:…".
func splitImage(name string) (host, repo, ref string, err error) {
	name, ref, pinned := strings.Cut(strings.TrimPrefix(strings.TrimSpace(name), "docker://"), "@")
	if i := strings.LastIndex(name, ":"); i > strings.LastIndex(name, "/") {
		if !pinned {
			ref = name[i+1:]
		}
		name = name[:i]
	} else if !pinned {
		ref = "latest"
	}
	host, repo, found := strings.Cut(name, "/")
	if !found || !strings.ContainsAny(host, ".:") && host != "localhost" {
		host, repo = "docker.io", name
	}
	if host == "docker.io" && !strings.Contains(repo, "/") {
		repo = "library/" + repo
	}
	if !imageRE.MatchString(host + "/" + repo + "@sha256:" + strings.Repeat("0", 64)) {
		return "", "", "", errors.New("this is not the name of an image on the internet, such as grafana/grafana:12")
	}
	if pinned && !digestRE.MatchString(ref) || !pinned && !tagRE.MatchString(ref) {
		return "", "", "", errors.New("the version of the image is not valid")
	}
	return host, repo, ref, nil
}

// Look finds the digest behind a name and what the image says about itself.
func (r *registry) Look(ctx context.Context, name string) (ImageInfo, error) {
	host, repo, ref, err := splitImage(name)
	if err != nil {
		return ImageInfo{}, err
	}
	server := host
	if host == "docker.io" {
		server = "registry-1.docker.io"
	}
	base := "https://" + server + "/v2/" + repo

	type descriptor struct {
		Digest   string `json:"digest"`
		Size     int64  `json:"size"`
		Platform struct {
			OS           string `json:"os"`
			Architecture string `json:"architecture"`
		} `json:"platform"`
	}
	var manifest struct {
		Manifests []descriptor `json:"manifests"`
		Config    descriptor   `json:"config"`
		Layers    []descriptor `json:"layers"`
	}
	digest, err := r.get(ctx, base+"/manifests/"+ref, ref, &manifest)
	if err != nil {
		return ImageInfo{}, err
	}
	if len(manifest.Manifests) > 0 {
		i := slices.IndexFunc(manifest.Manifests, func(d descriptor) bool {
			return d.Platform.OS == "linux" && d.Platform.Architecture == r.arch
		})
		if i < 0 {
			return ImageInfo{}, errors.New("there is no version of it for this device (" + r.arch + ")")
		}
		one := manifest.Manifests[i].Digest
		manifest.Manifests = nil
		if _, err := r.get(ctx, base+"/manifests/"+one, one, &manifest); err != nil {
			return ImageInfo{}, err
		}
	}
	var image struct {
		Architecture string `json:"architecture"`
		Config       struct {
			User         string
			ExposedPorts map[string]any
			Volumes      map[string]any
			Healthcheck  struct{ Test []string }
		} `json:"config"`
	}
	if !digestRE.MatchString(manifest.Config.Digest) {
		return ImageInfo{}, errors.New("this is not a container image")
	}
	if _, err := r.get(ctx, base+"/blobs/"+manifest.Config.Digest, manifest.Config.Digest, &image); err != nil {
		return ImageInfo{}, err
	}
	if image.Architecture != r.arch {
		return ImageInfo{}, errors.New("there is no version of it for this device (" + r.arch + ")")
	}
	info := ImageInfo{Image: host + "/" + repo + "@" + digest, User: image.Config.User, Root: isRoot(image.Config.User),
		Ports: []int{}, Volumes: []string{}, Health: simpleCheck(image.Config.Healthcheck.Test)}
	if !digestRE.MatchString(ref) {
		info.Tag = ref
	}
	for port := range image.Config.ExposedPorts {
		number, protocol, _ := strings.Cut(port, "/")
		n, err := strconv.Atoi(number)
		if err != nil || !between(n, 1, 65535) {
			continue
		}
		switch strings.ToLower(protocol) {
		case "", "tcp":
			info.Ports = append(info.Ports, n)
		case UDP:
			info.UDPPorts = append(info.UDPPorts, n)
		}
	}
	slices.Sort(info.Ports)
	slices.Sort(info.UDPPorts)
	for _, path := range slices.Sorted(maps.Keys(image.Config.Volumes)) {
		if path = strings.TrimSuffix(path, "/"); folderRE.MatchString(path) {
			info.Volumes = append(info.Volumes, path)
		}
	}
	var size int64
	for _, l := range manifest.Layers {
		size += l.Size
	}
	info.DownloadMB = int(size >> 20)
	return info, nil
}

// simpleCheck takes over the health check of an image when it is a plain
// command. Anything that needs a shell is left out.
func simpleCheck(test []string) []string {
	if len(test) < 2 {
		return nil
	}
	words := test[1:]
	if test[0] == "CMD-SHELL" {
		words = strings.Fields(strings.TrimSuffix(strings.TrimSpace(test[1]), "|| exit 1"))
	} else if test[0] != "CMD" {
		return nil
	}
	if len(words) == 0 || len(words) > 20 || slices.ContainsFunc(words, func(w string) bool { return !wordRE.MatchString(w) }) {
		return nil
	}
	return words
}

// get reads one JSON document and returns its digest. When ref is a digest, the
// document has to match it.
func (r *registry) get(ctx context.Context, address, ref string, into any) (string, error) {
	for try := 0; ; try++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
		if err != nil {
			return "", errors.New("the name of the image is not valid")
		}
		req.Header.Set("Accept", manifestTypes)
		if strings.Contains(address, "/blobs/") {
			req.Header.Set("Accept", "*/*")
		}
		switch {
		case r.token != "":
			req.Header.Set("Authorization", "Bearer "+r.token)
		case r.basic:
			req.SetBasicAuth(r.username, r.password)
		}
		res, err := r.client.Do(req)
		if err != nil {
			return "", errors.New("the registry could not be reached")
		}
		raw, err := io.ReadAll(io.LimitReader(res.Body, 4<<20))
		res.Body.Close()
		switch {
		case res.StatusCode == http.StatusUnauthorized && try == 0:
			if err := r.login(ctx, res.Header.Get("WWW-Authenticate")); err != nil {
				return "", err
			}
			continue
		case res.StatusCode == http.StatusUnauthorized || res.StatusCode == http.StatusForbidden || res.StatusCode == http.StatusNotFound:
			return "", r.denied()
		case res.StatusCode == http.StatusTooManyRequests:
			return "", errors.New("the registry asks to wait; try again later")
		case res.StatusCode != http.StatusOK || err != nil:
			return "", fmt.Errorf("the registry answered with status %d", res.StatusCode)
		}
		digest := fmt.Sprintf("sha256:%x", sha256.Sum256(raw))
		if strings.HasPrefix(ref, "sha256:") && ref != digest {
			return "", errors.New("the registry sent something other than what was asked for")
		}
		if ref == "" { // only asked whether it lets us in
			return "", nil
		}
		if json.Unmarshal(raw, into) != nil {
			return "", errors.New("the answer of the registry is not readable")
		}
		return digest, nil
	}
}

// denied is all that registries say about an image that somebody may not see.
func (r *registry) denied() error {
	if r.username != "" {
		return errors.New("it does not exist, or the saved login for this registry does not work or may not see it")
	}
	return errors.New("it does not exist or is private; for a private one, add a login for its registry first")
}

// try finds out whether a registry accepts the login. Some only notice a wrong
// one later, when an image is asked for.
func (r *registry) try(ctx context.Context, host string) error {
	server := host
	if host == "docker.io" {
		server = "registry-1.docker.io"
	}
	var answer any
	_, err := r.get(ctx, "https://"+server+"/v2/", "", &answer)
	if err != nil && err.Error() == r.denied().Error() {
		return errors.New("the registry does not accept this user name and password")
	}
	return err
}

// login gets a short-lived token: the one that registries give to everybody, or
// with a user name and password the one of that person.
func (r *registry) login(ctx context.Context, challenge string) error {
	private := r.denied()
	if kind, _, _ := strings.Cut(challenge, " "); strings.EqualFold(kind, "Basic") && r.username != "" {
		r.basic = true
		return nil
	}
	rest, ok := strings.CutPrefix(challenge, "Bearer ")
	if !ok {
		return private
	}
	values := map[string]string{}
	for _, m := range challengeRE.FindAllStringSubmatch(rest, -1) {
		values[m[1]] = m[2]
	}
	u, err := url.Parse(values["realm"])
	if err != nil || u.Scheme != "https" {
		return private
	}
	q := u.Query()
	for _, k := range []string{"service", "scope"} {
		if values[k] != "" {
			q.Set(k, values[k])
		}
	}
	u.RawQuery = q.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return private
	}
	if r.username != "" {
		req.SetBasicAuth(r.username, r.password)
	}
	res, err := r.client.Do(req)
	if err != nil {
		return errors.New("the registry could not be reached")
	}
	defer res.Body.Close()
	var answer struct {
		Token       string `json:"token"`
		AccessToken string `json:"access_token"`
	}
	if res.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&answer) != nil {
		return private
	}
	if r.token = answer.Token; r.token == "" {
		r.token = answer.AccessToken
	}
	if r.token == "" {
		return private
	}
	return nil
}

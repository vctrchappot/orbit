// Package releases reads the signed agent release the control plane hands out.
// It does not verify signatures: agents do that with a locally configured key,
// and nothing here is trusted by them.
package releases

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

type Artifact struct {
	OS   string `json:"os"`
	Arch string `json:"arch"`
	Name string `json:"name"`
}

type Release struct {
	Version   string     `json:"version"`
	Artifacts []Artifact `json:"artifacts"`
	Manifest  []byte     `json:"-"`
	Signature string     `json:"-"`
}

var (
	versionRE  = regexp.MustCompile(`^\d{1,5}\.\d{1,5}\.\d{1,5}$`)
	platformRE = regexp.MustCompile(`^(darwin|linux|windows)-(amd64|arm64)$`)
	nameRE     = regexp.MustCompile(`^compute-hub-agentw?(\.exe)?$`)
)

// Load returns the current release, or false when none is published.
func Load(dir string) (Release, bool) {
	raw, err := os.ReadFile(filepath.Join(dir, "manifest.json"))
	if err != nil || len(raw) > 1<<20 {
		return Release{}, false
	}
	sig, err := os.ReadFile(filepath.Join(dir, "manifest.sig"))
	if err != nil {
		return Release{}, false
	}
	var r Release
	if json.Unmarshal(raw, &r) != nil || !versionRE.MatchString(r.Version) {
		return Release{}, false
	}
	r.Manifest, r.Signature = raw, strings.TrimSpace(string(sig))
	return r, true
}

// helperRE names the files of the optional privileged helper, which has a
// manifest of its own in the subdirectory "helper".
var helperRE = regexp.MustCompile(`^orbit-helper(\.exe)?$`)

// LoadHelper returns the release of the helper, or false when there is none.
func LoadHelper(dir string) (Release, bool) { return Load(filepath.Join(dir, "helper")) }

// HelperFile is File for the helper. dir is the release directory of Orbit.
func (r Release) HelperFile(dir, platform, name string) (string, bool) {
	return r.file(filepath.Join(dir, "helper"), platform, name, helperRE)
}

// Platforms lists the "os-arch" pairs the release covers.
func (r Release) Platforms() []string {
	out := []string{}
	seen := map[string]bool{}
	for _, a := range r.Artifacts {
		p := a.OS + "-" + a.Arch
		if !seen[p] && platformRE.MatchString(p) {
			seen[p] = true
			out = append(out, p)
		}
	}
	return out
}

// File resolves a listed artifact to a path inside dir. Anything not named by
// the manifest, or not matching the fixed naming scheme, is refused.
func (r Release) File(dir, platform, name string) (string, bool) {
	return r.file(dir, platform, name, nameRE)
}

func (r Release) file(dir, platform, name string, allowed *regexp.Regexp) (string, bool) {
	if !platformRE.MatchString(platform) || !allowed.MatchString(name) {
		return "", false
	}
	for _, a := range r.Artifacts {
		if a.OS+"-"+a.Arch == platform && a.Name == name {
			return filepath.Join(dir, platform, name), true
		}
	}
	return "", false
}

// Newer reports whether version a is strictly newer than b. An unknown b
// (never reported) is not comparable.
func Newer(a, b string) bool {
	if !versionRE.MatchString(a) || !versionRE.MatchString(b) {
		return false
	}
	as, bs := strings.Split(a, "."), strings.Split(b, ".")
	for i := range as {
		x, _ := strconv.Atoi(as[i])
		y, _ := strconv.Atoi(bs[i])
		if x != y {
			return x > y
		}
	}
	return false
}

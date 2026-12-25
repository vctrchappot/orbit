// Package authkeys reads authorized_keys and keeps Orbit's own block in it.
// Lines outside the block are never changed.
package authkeys

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"net/netip"
	"regexp"
	"slices"
	"strings"
	"time"
)

const (
	begin = "# BEGIN Orbit keys (managed, edit in the dashboard)"
	end   = "# END Orbit keys"
)

// Types that may be distributed. DSA is broken; RSA must be long enough.
var allowedTypes = []string{
	"ssh-ed25519", "sk-ssh-ed25519@openssh.com", "ssh-rsa",
	"ecdsa-sha2-nistp256", "ecdsa-sha2-nistp384", "ecdsa-sha2-nistp521", "sk-ecdsa-sha2-nistp256@openssh.com",
}

// Key is one line of authorized_keys. The key itself is public.
type Key struct {
	Type        string `json:"type"`
	Bits        int    `json:"bits,omitempty"`
	Fingerprint string `json:"fingerprint"`
	Comment     string `json:"comment"`
	Options     string `json:"options,omitempty"`
	Managed     bool   `json:"managed"`
}

// Grant is a key Orbit puts on a device.
type Grant struct {
	ID        string     `json:"id"`
	PublicKey string     `json:"public_key"` // "type base64"
	Label     string     `json:"label"`
	ExpiresAt *time.Time `json:"expires_at,omitempty"`
	From      []string   `json:"from,omitempty"` // CIDRs the key may be used from
	// Probe marks a short-lived key that only proves that signing in works.
	Probe bool `json:"probe,omitempty"`
}

// ParsePublic checks "type base64 [comment]" and returns its parts.
func ParsePublic(line string) (typ, blob, fingerprint string, bits int, err error) {
	f := strings.Fields(line)
	if len(f) < 2 || strings.ContainsAny(line, "\r\n") {
		return "", "", "", 0, errors.New("not an SSH public key")
	}
	raw, derr := base64.StdEncoding.DecodeString(f[1])
	if derr != nil || len(raw) > 4096 {
		return "", "", "", 0, errors.New("not an SSH public key")
	}
	inner, rest, ok := field(raw)
	if !ok || string(inner) != f[0] {
		return "", "", "", 0, errors.New("the key does not match its type")
	}
	if f[0] == "ssh-rsa" {
		_, more, ok1 := field(rest)
		n, _, ok2 := field(more)
		if !ok1 || !ok2 {
			return "", "", "", 0, errors.New("the RSA key is damaged")
		}
		n = bytes.TrimLeft(n, "\x00")
		bits = len(n) * 8
	}
	sum := sha256.Sum256(raw)
	return f[0], f[1], "SHA256:" + base64.RawStdEncoding.EncodeToString(sum[:]), bits, nil
}

func field(b []byte) (value, rest []byte, ok bool) {
	if len(b) < 4 {
		return nil, nil, false
	}
	n := binary.BigEndian.Uint32(b)
	if uint64(n) > uint64(len(b)-4) {
		return nil, nil, false
	}
	return b[4 : 4+n], b[4+n:], true
}

// Parse lists the keys of a file. Damaged lines are skipped, as sshd does.
func Parse(text string) []Key {
	out := []Key{}
	managed := false
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		switch {
		case line == begin:
			managed = true
			continue
		case line == end:
			managed = false
			continue
		case line == "" || strings.HasPrefix(line, "#"):
			continue
		}
		options, rest := splitOptions(line)
		typ, _, fp, bits, err := ParsePublic(rest)
		if err != nil {
			continue
		}
		comment := ""
		if f := strings.Fields(rest); len(f) > 2 {
			comment = strings.Join(f[2:], " ")
		}
		out = append(out, Key{Type: typ, Bits: bits, Fingerprint: fp, Comment: clip(comment, 120), Options: clip(options, 300), Managed: managed})
	}
	return out
}

func clip(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s
}

// splitOptions cuts the leading options, which may contain quoted spaces.
func splitOptions(line string) (options, rest string) {
	first, _, _ := strings.Cut(line, " ")
	if strings.HasPrefix(first, "ssh-") || strings.HasPrefix(first, "ecdsa-") || strings.HasPrefix(first, "sk-") {
		return "", line
	}
	quoted := false
	for i := 0; i < len(line); i++ {
		switch {
		case line[i] == '\\' && quoted:
			i++
		case line[i] == '"':
			quoted = !quoted
		case (line[i] == ' ' || line[i] == '\t') && !quoted:
			return line[:i], strings.TrimSpace(line[i:])
		}
	}
	return "", line
}

var labelRE = regexp.MustCompile(`[^A-Za-z0-9 @._-]+`)

// Line renders a grant. zone is the device's: OpenSSH before 9.1 reads expiry
// times as local ones.
func (g Grant) Line(zone *time.Location) (string, error) {
	typ, blob, _, bits, err := ParsePublic(g.PublicKey)
	if err != nil {
		return "", err
	}
	if !slices.Contains(allowedTypes, typ) {
		return "", fmt.Errorf("keys of type %s are not allowed", typ)
	}
	if typ == "ssh-rsa" && bits < 3072 {
		return "", errors.New("RSA keys need at least 3072 bits")
	}
	var options []string
	if g.Probe {
		if g.ExpiresAt == nil {
			return "", errors.New("a test key needs an expiry")
		}
		options = append(options, "restrict", `command="true"`)
	}
	if len(g.From) > 0 {
		for _, cidr := range g.From {
			if _, err := netip.ParsePrefix(cidr); err != nil {
				return "", fmt.Errorf("invalid network %q", cidr)
			}
		}
		options = append(options, `from="`+strings.Join(g.From, ",")+`"`)
	}
	if g.ExpiresAt != nil {
		options = append(options, `expiry-time="`+g.ExpiresAt.In(zone).Format("200601021504")+`"`)
	}
	line := typ + " " + blob + " orbit:" + labelRE.ReplaceAllString(g.ID, "") + " " + strings.TrimSpace(clip(labelRE.ReplaceAllString(g.Label, "-"), 60))
	if len(options) > 0 {
		line = strings.Join(options, ",") + " " + line
	}
	return strings.TrimSpace(line), nil
}

// Update replaces Orbit's block. No grants removes it.
func Update(text string, grants []Grant, now time.Time, zone *time.Location) (string, error) {
	var lines []string
	for _, g := range grants {
		if g.ExpiresAt != nil && !g.ExpiresAt.After(now) {
			continue
		}
		line, err := g.Line(zone)
		if err != nil {
			return "", fmt.Errorf("%s: %w", g.Label, err)
		}
		lines = append(lines, line)
	}
	kept, inside := []string{}, false
	for _, line := range strings.Split(text, "\n") {
		switch strings.TrimSpace(line) {
		case begin:
			inside = true
			continue
		case end:
			if inside {
				inside = false
				continue
			}
		}
		if !inside {
			kept = append(kept, line)
		}
	}
	if inside {
		return "", errors.New("the end of Orbit's block in authorized_keys is missing; repair the file by hand")
	}
	out := strings.TrimRight(strings.Join(kept, "\n"), "\n")
	if out != "" {
		out += "\n"
	}
	if len(lines) == 0 {
		return out, nil
	}
	return out + begin + "\n" + strings.Join(lines, "\n") + "\n" + end + "\n", nil
}

package auth

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"

	"golang.org/x/crypto/argon2"
)

const (
	SessionCookieName = "ch_session"

	argonTime    = 2
	argonMemory  = 64 * 1024 // 64 MiB
	argonThreads = 1
	argonKeyLen  = 32
	saltLen      = 16
)

var (
	ErrWeakPassword = errors.New("password must be at least 12 characters")
)

// Every check takes 64 MiB. The rest waits, so that many sign-ins at the same
// time cannot use up the memory of the machine.
var hashing = make(chan struct{}, 4)

func derive(password string, salt []byte, iter, mem uint32, threads uint8, size uint32) []byte {
	hashing <- struct{}{}
	defer func() { <-hashing }()
	return argon2.IDKey([]byte(password), salt, iter, mem, threads, size)
}

// NobodysHash has the form of a real one but belongs to no password.
var NobodysHash = func() string {
	b := make([]byte, saltLen+argonKeyLen)
	_, _ = rand.Read(b)
	return encodeHash(b[:saltLen], b[saltLen:])
}()

func encodeHash(salt, hash []byte) string {
	return fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s", argon2.Version, argonMemory, argonTime, argonThreads,
		base64.RawStdEncoding.EncodeToString(salt), base64.RawStdEncoding.EncodeToString(hash))
}

func HashPassword(password string) (string, error) {
	if len(password) < 12 {
		return "", ErrWeakPassword
	}
	salt := make([]byte, saltLen)
	if _, err := rand.Read(salt); err != nil {
		return "", fmt.Errorf("generate salt: %w", err)
	}
	return encodeHash(salt, derive(password, salt, argonTime, argonMemory, argonThreads, argonKeyLen)), nil
}

func VerifyPassword(password, encoded string) bool {
	parts := strings.Split(encoded, "$")
	if len(parts) != 6 || parts[1] != "argon2id" {
		return false
	}
	var mem uint32
	var iter uint32
	var threads uint8
	if _, err := fmt.Sscanf(parts[3], "m=%d,t=%d,p=%d", &mem, &iter, &threads); err != nil {
		return false
	}
	if mem == 0 || iter == 0 || threads == 0 {
		return false
	}
	salt, err := base64.RawStdEncoding.DecodeString(parts[4])
	if err != nil || len(salt) == 0 {
		return false
	}
	expected, err := base64.RawStdEncoding.DecodeString(parts[5])
	if err != nil || len(expected) == 0 {
		return false
	}
	actual := derive(password, salt, iter, mem, threads, uint32(len(expected)))
	return subtle.ConstantTimeCompare(actual, expected) == 1
}

// GenerateToken returns a cryptographically random URL-safe token, its SHA-256 hex hash, and a short non-secret prefix.
func GenerateToken(prefix string, numBytes int) (raw, hash, displayPrefix string, err error) {
	if numBytes < 16 {
		numBytes = 32
	}
	buf := make([]byte, numBytes)
	if _, err = rand.Read(buf); err != nil {
		return "", "", "", fmt.Errorf("generate token: %w", err)
	}
	encoded := base64.RawURLEncoding.EncodeToString(buf)
	raw = prefix + encoded
	hash = HashToken(raw)
	if len(raw) > len(prefix)+8 {
		displayPrefix = raw[:len(prefix)+8]
	} else {
		displayPrefix = raw
	}
	return raw, hash, displayPrefix, nil
}

func GenerateID(prefix string) string {
	buf := make([]byte, 12)
	_, _ = rand.Read(buf)
	return prefix + "_" + hex.EncodeToString(buf)
}

func HashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func ConstantTimeEqual(a, b string) bool {
	if len(a) == 0 || len(b) == 0 {
		return false
	}
	ha := sha256.Sum256([]byte(a))
	hb := sha256.Sum256([]byte(b))
	return subtle.ConstantTimeCompare(ha[:], hb[:]) == 1
}

// SetupTokenGate holds the one-time setup token in memory until consumed.
type SetupTokenGate struct {
	mu    sync.Mutex
	token string
}

func NewSetupTokenGate(token string) *SetupTokenGate {
	return &SetupTokenGate{token: strings.TrimSpace(token)}
}

func (g *SetupTokenGate) Enabled() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.token != ""
}

func (g *SetupTokenGate) Verify(candidate string) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.token == "" {
		return false
	}
	return ConstantTimeEqual(g.token, strings.TrimSpace(candidate))
}

func (g *SetupTokenGate) Consume() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.token = ""
}

// IsOriginAllowed checks the request Origin against the configured allowlist or same-host match.
func IsOriginAllowed(r *http.Request, allowedOrigins []string) bool {
	origin := strings.TrimSpace(strings.TrimRight(r.Header.Get("Origin"), "/"))
	if origin == "" {
		// Allow non-browser clients (CLI/curl/native agent) without Origin header.
		return true
	}
	for _, allowed := range allowedOrigins {
		if strings.EqualFold(origin, allowed) {
			return true
		}
	}
	u, err := url.Parse(origin)
	if err != nil {
		return false
	}
	return strings.EqualFold(u.Host, r.Host)
}

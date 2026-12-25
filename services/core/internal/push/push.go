// Package push sends encrypted Web Push messages (RFC 8030, 8188, 8291, 8292)
// to the push services browsers use. The services see when a message is sent and
// how large it is, but not what it says.
package push

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// MaxPayload keeps a message within the 4096 bytes every push service accepts.
const MaxPayload = 3000

const recordSize = 4096

var b64 = base64.RawURLEncoding

// ErrGone means the browser no longer accepts messages for this subscription.
var ErrGone = errors.New("the browser no longer accepts messages")

// Subscription is what a browser hands out for sending to it.
type Subscription struct {
	Endpoint string
	P256dh   string
	Auth     string
}

// services are the only hosts messages go to. The endpoint comes from a
// browser, so without this list it could point the server at any address.
var services = []string{
	"push.apple.com",
	"fcm.googleapis.com",
	"push.services.mozilla.com",
	"notify.windows.com",
}

func decode(s string) ([]byte, error) { return b64.DecodeString(strings.TrimRight(s, "=")) }

// Validate checks a subscription received from a browser.
func (s Subscription) Validate() error {
	u, err := url.Parse(s.Endpoint)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Port() != "" || len(s.Endpoint) > 1024 {
		return errors.New("the push address is not valid")
	}
	host, known := strings.ToLower(u.Hostname()), false
	for _, name := range services {
		known = known || host == name || strings.HasSuffix(host, "."+name)
	}
	if !known {
		return errors.New("the push service of this browser is not supported")
	}
	key, err := decode(s.P256dh)
	if err != nil {
		return errors.New("the push key is not valid")
	}
	if _, err := ecdh.P256().NewPublicKey(key); err != nil {
		return errors.New("the push key is not valid")
	}
	if secret, err := decode(s.Auth); err != nil || len(secret) != 16 {
		return errors.New("the push secret is not valid")
	}
	return nil
}

// Client signs and sends messages with the server's own key.
type Client struct {
	key     *ecdsa.PrivateKey
	public  string
	contact string
	http    *http.Client
}

// New loads the signing key, or creates it on first use. The contact is what
// push services require as a way to reach the sender.
func New(keyPath, contact string) (*Client, error) {
	key, err := loadKey(keyPath)
	if err != nil {
		return nil, err
	}
	pub, err := key.PublicKey.ECDH()
	if err != nil {
		return nil, err
	}
	return &Client{
		key: key, public: b64.EncodeToString(pub.Bytes()), contact: contact,
		http: &http.Client{
			Timeout:       15 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}, nil
}

func loadKey(path string) (*ecdsa.PrivateKey, error) {
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return createKey(path)
	}
	if err != nil {
		return nil, err
	}
	block, _ := pem.Decode(raw)
	if block == nil {
		return nil, fmt.Errorf("%s holds no key", path)
	}
	parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, err
	}
	key, ok := parsed.(*ecdsa.PrivateKey)
	if !ok || key.Curve != elliptic.P256() {
		return nil, fmt.Errorf("%s holds a key of the wrong kind", path)
	}
	return key, nil
}

func createKey(path string) (*ecdsa.PrivateKey, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, err
	}
	if err := pem.Encode(f, &pem.Block{Type: "PRIVATE KEY", Bytes: der}); err != nil {
		f.Close()
		return nil, err
	}
	return key, f.Close()
}

// PublicKey is what browsers need to subscribe.
func (c *Client) PublicKey() string { return c.public }

// token is the signed proof of who sends, valid for one push service (RFC 8292).
func (c *Client) token(endpoint string, now time.Time) (string, error) {
	u, err := url.Parse(endpoint)
	if err != nil {
		return "", err
	}
	claims, err := json.Marshal(map[string]any{"aud": u.Scheme + "://" + u.Host, "exp": now.Add(12 * time.Hour).Unix(), "sub": c.contact})
	if err != nil {
		return "", err
	}
	unsigned := b64.EncodeToString([]byte(`{"typ":"JWT","alg":"ES256"}`)) + "." + b64.EncodeToString(claims)
	sum := sha256.Sum256([]byte(unsigned))
	r, s, err := ecdsa.Sign(rand.Reader, c.key, sum[:])
	if err != nil {
		return "", err
	}
	sig := make([]byte, 64)
	r.FillBytes(sig[:32])
	s.FillBytes(sig[32:])
	return unsigned + "." + b64.EncodeToString(sig), nil
}

// Send delivers one message. It returns ErrGone when the subscription is over.
// Messages with the same topic replace each other while a device is offline.
func (c *Client) Send(ctx context.Context, sub Subscription, payload []byte, topic string, ttl time.Duration) error {
	if err := sub.Validate(); err != nil {
		return err
	}
	sender, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		return err
	}
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return err
	}
	body, err := encrypt(sub, payload, sender, salt)
	if err != nil {
		return err
	}
	token, err := c.token(sub.Endpoint, time.Now())
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, sub.Endpoint, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "vapid t="+token+", k="+c.public)
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set("Content-Encoding", "aes128gcm")
	req.Header.Set("TTL", strconv.Itoa(int(ttl.Seconds())))
	req.Header.Set("Urgency", "high")
	if topic != "" {
		sum := sha256.Sum256([]byte(topic))
		req.Header.Set("Topic", b64.EncodeToString(sum[:24]))
	}
	res, err := c.http.Do(req)
	if err != nil {
		// The error text of the client holds the address, which is a secret.
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return &SendError{Text: "the push service could not be reached: " + err.Error(), Retry: true}
	}
	defer res.Body.Close()
	reason, _ := io.ReadAll(io.LimitReader(res.Body, 200))
	switch {
	case res.StatusCode >= 200 && res.StatusCode < 300:
		return nil
	case res.StatusCode == http.StatusNotFound || res.StatusCode == http.StatusGone:
		return ErrGone
	}
	return &SendError{
		Text:  strings.TrimSpace(fmt.Sprintf("the push service answered %d %s", res.StatusCode, reason)),
		Retry: res.StatusCode == http.StatusTooManyRequests || res.StatusCode >= 500,
	}
}

// SendError is a failed delivery; Retry says whether trying again can help.
type SendError struct {
	Text  string
	Retry bool
}

func (e *SendError) Error() string { return e.Text }

// encrypt produces the single aes128gcm record of RFC 8291.
func encrypt(sub Subscription, payload []byte, sender *ecdh.PrivateKey, salt []byte) ([]byte, error) {
	if len(payload) > MaxPayload {
		return nil, errors.New("the message is too long")
	}
	rawKey, err := decode(sub.P256dh)
	if err != nil {
		return nil, err
	}
	receiver, err := ecdh.P256().NewPublicKey(rawKey)
	if err != nil {
		return nil, err
	}
	secret, err := decode(sub.Auth)
	if err != nil {
		return nil, err
	}
	shared, err := sender.ECDH(receiver)
	if err != nil {
		return nil, err
	}
	own := sender.PublicKey().Bytes()
	cek, nonce, err := keys(shared, secret, rawKey, own, salt)
	if err != nil {
		return nil, err
	}
	gcm, err := newGCM(cek)
	if err != nil {
		return nil, err
	}
	out := append([]byte{}, salt...)
	out = binary.BigEndian.AppendUint32(out, recordSize)
	out = append(out, byte(len(own)))
	out = append(out, own...)
	// 0x02 marks the last record.
	return gcm.Seal(out, nonce, append(append([]byte{}, payload...), 2), nil), nil
}

func newGCM(key []byte) (cipher.AEAD, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

func keys(shared, secret, receiver, sender, salt []byte) (cek, nonce []byte, err error) {
	info := "WebPush: info\x00" + string(receiver) + string(sender)
	ikm, err := hkdf.Key(sha256.New, shared, secret, info, 32)
	if err != nil {
		return nil, nil, err
	}
	if cek, err = hkdf.Key(sha256.New, ikm, salt, "Content-Encoding: aes128gcm\x00", 16); err != nil {
		return nil, nil, err
	}
	nonce, err = hkdf.Key(sha256.New, ikm, salt, "Content-Encoding: nonce\x00", 12)
	return cek, nonce, err
}

package push

import (
	"context"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"math/big"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The example of RFC 8291, section 5 and appendix A.
const (
	rfcReceiverKey  = "BCVxsr7N_eNgVRqvHtD0zTZsEc6-VV-JvLexhqUzORcxaOzi6-AYWXvTBHm4bjyPjs7Vd8pZGH6SRpkNtoIAiw4"
	rfcReceiverPriv = "q1dXpw3UpT5VOmu_cf_v6ih07Aems3njxI-JWgLcM94"
	rfcAuth         = "BTBZMqHH6r4Tts7J_aSIgg"
	rfcSender       = "yfWPiYE-n46HLnH0KqZOF1fJJU3MYrct3AELtAQ-oRw"
	rfcSalt         = "DGv6ra1nlYgDCS1FRnbzlw"
	rfcText         = "When I grow up, I want to be a watermelon"
	rfcMessage      = "DGv6ra1nlYgDCS1FRnbzlwAAEABBBP4z9KsN6nGRTbVYI_c7VJSPQTBtkgcy27mlmlMoZIIgDll6e3vCYLocInmYWAmS6TlzAC8wEqKK6PBru3jl7A_yl95bQpu6cVPTpK4Mqgkf1CXztLVBSt2Ks3oZwbuwXPXLWyouBWLVWGNWQexSgSxsj_Qulcy4a-fN"
)

func must(t *testing.T, s string) []byte {
	t.Helper()
	b, err := decode(s)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestEncryptMatchesRFC8291(t *testing.T) {
	sender, err := ecdh.P256().NewPrivateKey(must(t, rfcSender))
	if err != nil {
		t.Fatal(err)
	}
	got, err := encrypt(Subscription{P256dh: rfcReceiverKey, Auth: rfcAuth}, []byte(rfcText), sender, must(t, rfcSalt))
	if err != nil {
		t.Fatal(err)
	}
	if b64.EncodeToString(got) != rfcMessage {
		t.Fatalf("got  %s\nwant %s", b64.EncodeToString(got), rfcMessage)
	}
}

func open(t *testing.T, msg []byte) string {
	t.Helper()
	priv, err := ecdh.P256().NewPrivateKey(must(t, rfcReceiverPriv))
	if err != nil {
		t.Fatal(err)
	}
	salt, own := msg[:16], msg[21:86]
	pub, err := ecdh.P256().NewPublicKey(own)
	if err != nil {
		t.Fatal(err)
	}
	shared, _ := priv.ECDH(pub)
	cek, nonce, err := keys(shared, must(t, rfcAuth), must(t, rfcReceiverKey), own, salt)
	if err != nil {
		t.Fatal(err)
	}
	gcm, _ := newGCM(cek)
	plain, err := gcm.Open(nil, nonce, msg[86:], nil)
	if err != nil {
		t.Fatal(err)
	}
	return string(plain[:len(plain)-1])
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestSendSignsAndReportsResults(t *testing.T) {
	path := filepath.Join(t.TempDir(), "push.key")
	c, err := New(path, "mailto:orbit@example.com")
	if err != nil {
		t.Fatal(err)
	}
	if st, err := os.Stat(path); err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("key file: %v %v", st, err)
	}
	again, err := New(path, "")
	if err != nil || again.PublicKey() != c.PublicKey() {
		t.Fatal("the key must survive a restart")
	}
	status := 201
	c.http.Transport = roundTrip(func(r *http.Request) (*http.Response, error) {
		body, _ := io.ReadAll(r.Body)
		if got := open(t, body); got != "hello" {
			t.Errorf("payload %q", got)
		}
		auth := r.Header.Get("Authorization")
		token, key, ok := strings.Cut(strings.TrimPrefix(auth, "vapid t="), ", k=")
		if !ok || key != c.PublicKey() {
			t.Errorf("authorization %q", auth)
		}
		parts := strings.Split(token, ".")
		sum := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
		sig := must(t, parts[2])
		if !ecdsa.Verify(&c.key.PublicKey, sum[:], new(big.Int).SetBytes(sig[:32]), new(big.Int).SetBytes(sig[32:])) {
			t.Error("bad signature")
		}
		var claims map[string]any
		_ = json.Unmarshal(must(t, parts[1]), &claims)
		if claims["aud"] != "https://web.push.apple.com" {
			t.Errorf("audience %v", claims["aud"])
		}
		if n := len(r.Header.Get("Topic")); n != 32 {
			t.Errorf("topic has %d characters", n)
		}
		return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader("why")), Header: http.Header{}}, nil
	})
	sub := Subscription{Endpoint: "https://web.push.apple.com/abc", P256dh: rfcReceiverKey, Auth: rfcAuth}
	send := func() error { return c.Send(context.Background(), sub, []byte("hello"), "disk:1", 60e9) }
	if err := send(); err != nil {
		t.Fatal(err)
	}
	status = 410
	if err := send(); !errors.Is(err, ErrGone) {
		t.Fatalf("410: %v", err)
	}
	for code, retry := range map[int]bool{403: false, 302: false, 429: true, 503: true} {
		status = code
		var se *SendError
		if err := send(); !errors.As(err, &se) || se.Retry != retry {
			t.Errorf("%d: %v", code, err)
		}
	}
}

func TestValidateOnlyAllowsPushServices(t *testing.T) {
	for endpoint, want := range map[string]bool{
		"https://web.push.apple.com/x":                    true,
		"https://fcm.googleapis.com/fcm/send/x":           true,
		"https://updates.push.services.mozilla.com/x":     true,
		"https://wns2-par02p.notify.windows.com/w/?token": true,
		"http://web.push.apple.com/x":                     false,
		"https://web.push.apple.com:8080/x":               false,
		"https://a@web.push.apple.com/x":                  false,
		"https://evilpush.apple.com.example.com/x":        false,
		"https://notfcm.googleapis.com/x":                 false,
		"https://127.0.0.1/x":                             false,
		"https://192.168.1.1/":                            false,
	} {
		err := Subscription{Endpoint: endpoint, P256dh: rfcReceiverKey, Auth: rfcAuth}.Validate()
		if (err == nil) != want {
			t.Errorf("%s: %v", endpoint, err)
		}
	}
	if (Subscription{Endpoint: "https://web.push.apple.com/x", P256dh: "AAAA", Auth: rfcAuth}).Validate() == nil {
		t.Error("a broken key was accepted")
	}
}

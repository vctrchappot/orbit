package auth

import (
	"net/http/httptest"
	"testing"
)

func TestHashAndVerifyPassword(t *testing.T) {
	pw := "correct-horse-battery-staple"
	hash, err := HashPassword(pw)
	if err != nil {
		t.Fatalf("HashPassword failed: %v", err)
	}
	if !VerifyPassword(pw, hash) {
		t.Fatal("expected password to verify")
	}
	if VerifyPassword("wrong-password", hash) {
		t.Fatal("expected wrong password to fail verification")
	}
	if _, err := HashPassword("short"); err == nil {
		t.Fatal("expected short password to be rejected")
	}
}

func TestSetupTokenGate(t *testing.T) {
	gate := NewSetupTokenGate("secret-once")
	if !gate.Enabled() {
		t.Fatal("expected gate enabled")
	}
	if gate.Verify("wrong") {
		t.Fatal("expected wrong token rejected")
	}
	if !gate.Verify("secret-once") {
		t.Fatal("expected valid token accepted")
	}
	gate.Consume()
	if gate.Enabled() || gate.Verify("secret-once") {
		t.Fatal("expected consumed gate to stay disabled")
	}
}

func TestOriginAllowed(t *testing.T) {
	allowed := []string{"http://localhost:3000", "https://vivo.tailnet.ts.net"}

	cases := []struct {
		name   string
		origin string
		host   string
		want   bool
	}{
		{"empty origin allowed for non-browser", "", "localhost:8080", true},
		{"explicit allowlist match", "https://vivo.tailnet.ts.net", "127.0.0.1:8080", true},
		{"same host allowed", "http://127.0.0.1:8080", "127.0.0.1:8080", true},
		{"evil origin blocked", "https://evil.example", "localhost:8080", false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest("POST", "http://"+tc.host+"/api/v1/auth/login", nil)
			if tc.origin != "" {
				req.Header.Set("Origin", tc.origin)
			}
			if got := IsOriginAllowed(req, allowed); got != tc.want {
				t.Fatalf("IsOriginAllowed=%v, want %v", got, tc.want)
			}
		})
	}
}

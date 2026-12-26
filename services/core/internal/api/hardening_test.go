package api

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"errors"
	"net/http"
	"net/http/cookiejar"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/vctr/compute-hub/services/core/internal/model"
	"golang.org/x/crypto/ssh"
)

func sshKeyPEM(t *testing.T) string {
	t.Helper()
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	block, err := ssh.MarshalPrivateKey(key, "")
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(block))
}

func (b *securityBench) device(name, address string) model.Device {
	b.Helper()
	var out struct{ Device model.Device }
	decodeBody(b.T, postJSON(b.T, b.client, b.ts.URL+"/api/v1/devices", map[string]any{"name": name, "os": "linux", "tailscale_ip": address}), http.StatusCreated, &out)
	return out.Device
}

// The rules are per device, so a session must not lead to another one.
func TestSSHStaysOnTheDevice(t *testing.T) {
	b := newSecurityBench(t)
	mine, other := b.device("mine", "100.64.0.1"), b.device("other", "100.64.0.2")
	twin := b.device("twin", "100.64.0.2")
	_, op := addUser(t, b.ts, b.client, "operator@example.com", model.RoleOperator)
	decodeBody(t, postJSON(t, b.client, b.ts.URL+"/api/v1/security/access", map[string]any{"role": "operator", "device_id": other.ID, "denied": []string{"ssh"}}), http.StatusCreated, nil)
	key := sshKeyPEM(t)
	for name, c := range map[string]struct {
		device, host string
		want         int
	}{
		"own address":                      {mine.ID, "", http.StatusCreated},
		"own address in words":             {mine.ID, "100.64.0.1", http.StatusCreated},
		"another device":                   {mine.ID, "100.64.0.2", http.StatusBadRequest},
		"the server itself":                {mine.ID, "127.0.0.1", http.StatusBadRequest},
		"the server by name":               {mine.ID, "localhost", http.StatusBadRequest},
		"something at home":                {mine.ID, "192.168.1.1", http.StatusBadRequest},
		"a forbidden device":               {other.ID, "", http.StatusForbidden},
		"a forbidden address, by a detour": {twin.ID, "", http.StatusForbidden},
	} {
		t.Run(name, func(t *testing.T) {
			decodeBody(t, postJSON(t, op, b.ts.URL+"/api/v1/devices/"+c.device+"/sessions",
				map[string]any{"kind": "ssh", "ssh_username": "sam", "target_host": c.host, "private_key_pem": key}), c.want, nil)
		})
	}
}

func TestServerKeyNeedsAdminAndPassword(t *testing.T) {
	b := newSecurityBench(t)
	path := filepath.Join(t.TempDir(), "key")
	if err := os.WriteFile(path, []byte(sshKeyPEM(t)), 0o600); err != nil {
		t.Fatal(err)
	}
	b.srv.cfg.SSHKeyPath = path
	url := b.ts.URL + "/api/v1/devices/" + b.device("box", "100.64.0.1").ID + "/sessions"
	_, op := addUser(t, b.ts, b.client, "operator@example.com", model.RoleOperator)
	open := func(c *http.Client, password string, want int) {
		t.Helper()
		decodeBody(t, postJSON(t, c, url, map[string]any{"kind": "ssh", "ssh_username": "sam", "password": password}), want, nil)
	}
	open(op, "another-long-password-1", http.StatusForbidden)
	open(b.client, "", http.StatusForbidden)
	open(b.client, ownerPassword, http.StatusCreated)
}

func TestHostKeyIsRemembered(t *testing.T) {
	b := newSecurityBench(t)
	id := b.device("box", "100.64.0.1").ID
	for i, c := range []struct {
		address, key, accept string
		want                 bool
	}{
		{"100.64.0.1:22", "SHA256:a", "", true},
		{"100.64.0.1:22", "SHA256:a", "", true},
		{"100.64.0.1:22", "SHA256:b", "", false},
		{"100.64.0.1:22", "SHA256:b", "SHA256:c", false},
		{"100.64.0.1:2222", "SHA256:b", "", true},
		{"100.64.0.1:22", "SHA256:b", "SHA256:b", true},
		{"100.64.0.1:22", "SHA256:a", "", false},
	} {
		if got, err := b.store.TrustHostKey(context.Background(), id, c.address, c.key, c.accept); err != nil || got != c.want {
			t.Errorf("step %d: %v %v, want %v", i, got, err, c.want)
		}
	}
}

func TestSignOutEndsConnections(t *testing.T) {
	b := newSecurityBench(t)
	user, first := addUser(t, b.ts, b.client, "viewer@example.com", model.RoleViewer)
	jar, _ := cookiejar.New(nil)
	second := &http.Client{Jar: jar, Timeout: 10 * time.Second}
	decodeBody(t, postJSON(t, second, b.ts.URL+"/api/v1/auth/login", map[string]string{"email": user.Email, "password": "another-long-password-1"}), http.StatusOK, nil)
	listen := func(c *http.Client) chan struct{} {
		conn, _, err := websocket.Dial(context.Background(), "ws"+strings.TrimPrefix(b.ts.URL, "http")+"/api/v1/ws/events", &websocket.DialOptions{HTTPClient: &http.Client{Jar: c.Jar}})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = conn.CloseNow() })
		over := make(chan struct{})
		go func() {
			defer close(over)
			for {
				if _, _, err := conn.Read(context.Background()); err != nil {
					return
				}
			}
		}()
		return over
	}
	ended := func(c chan struct{}, wait time.Duration) bool {
		select {
		case <-c:
			return true
		case <-time.After(wait):
			return false
		}
	}
	one, two := listen(first), listen(second)
	soon(t, "both are connected", func() bool { return len(b.srv.liveUses()) == 2 })
	decodeBody(t, postJSON(t, first, b.ts.URL+"/api/v1/auth/logout", nil), http.StatusNoContent, nil)
	if !ended(one, 5*time.Second) {
		t.Fatal("still connected after signing out")
	}
	if ended(two, 100*time.Millisecond) {
		t.Fatal("signing out ended the connection of another browser")
	}
	decodeBody(t, call(t, b.client, "PATCH", b.ts.URL+"/api/v1/users/"+user.ID, map[string]any{"password": "the-newest-password-2", "current_password": ownerPassword}), http.StatusOK, nil)
	if !ended(two, 5*time.Second) {
		t.Fatal("still connected after a new password")
	}
}

// Many guesses at the same time must not get past the limit together.
func TestGuessesAtTheSameTime(t *testing.T) {
	a := newAttempts(5, time.Minute)
	var tried atomic.Int32
	var wg sync.WaitGroup
	for range 100 {
		wg.Go(func() {
			if _, ok := a.begin("sam"); ok {
				tried.Add(1)
			}
		})
	}
	wg.Wait()
	if tried.Load() != 5 {
		t.Fatalf("%d guesses, want 5", tried.Load())
	}
	if _, ok := a.begin("kim"); !ok {
		t.Fatal("one user blocks another")
	}
	a.succeeded("sam")
	if _, ok := a.begin("sam"); !ok {
		t.Fatal("a right password counts as a failure")
	}
	short := newAttempts(1, time.Millisecond)
	short.begin("sam")
	time.Sleep(3 * time.Millisecond)
	if _, ok := short.begin("sam"); !ok || len(short.byID) != 1 {
		t.Fatal("old guesses are kept")
	}
}

func TestTokenNeedsPasswordAndHidesAudit(t *testing.T) {
	b := newSecurityBench(t)
	id := b.device("box", "").ID
	mint := func(password string, scopes []string, want int) string {
		t.Helper()
		var out struct{ Token string }
		decodeBody(t, postJSON(t, b.client, b.ts.URL+"/api/v1/api-tokens", map[string]any{"name": "t", "scopes": scopes, "password": password}), want, &out)
		return out.Token
	}
	mint("", []string{"read:devices"}, http.StatusForbidden)
	mint("wrong", []string{"read:devices"}, http.StatusForbidden)
	entries := func(token string) int {
		t.Helper()
		var out struct {
			AuditLogs []model.AuditLog `json:"audit_logs"`
		}
		decodeBody(t, sendAs(t, http.DefaultClient, "GET", b.ts.URL+"/api/v1/devices/"+id, token, nil), http.StatusOK, &out)
		return len(out.AuditLogs)
	}
	if n := entries(mint(ownerPassword, []string{"read:devices"}, http.StatusCreated)); n != 0 {
		t.Errorf("a token without read:audit sees %d entries", n)
	}
	if entries(mint(ownerPassword, []string{"read:devices", "read:audit"}, http.StatusCreated)) == 0 {
		t.Error("a token with read:audit sees nothing")
	}
}

func TestDeviceAddressesAreAddresses(t *testing.T) {
	b := newSecurityBench(t)
	id := b.device("box", " 100.64.0.1 ").ID
	for _, field := range []string{"tailscale_ip", "lan_ip", "broadcast_address"} {
		decodeBody(t, call(t, b.client, "PATCH", b.ts.URL+"/api/v1/devices/"+id, map[string]any{field: "-oProxyCommand=x"}), http.StatusBadRequest, nil)
		decodeBody(t, call(t, b.client, "PATCH", b.ts.URL+"/api/v1/devices/"+id, map[string]any{field: ""}), http.StatusOK, nil)
	}
	decodeBody(t, postJSON(t, b.client, b.ts.URL+"/api/v1/devices", map[string]any{"name": "x", "lan_ip": "1.2.3.4; reboot"}), http.StatusBadRequest, nil)
}

// A workflow runs with the rights that its owner has now.
func TestStepsNeedTheOwnersRights(t *testing.T) {
	b := newSecurityBench(t)
	ctx := context.Background()
	user, _ := addUser(t, b.ts, b.client, "operator@example.com", model.RoleOperator)
	step := func(action string) model.WorkflowStep {
		return model.WorkflowStep{Type: "device_action", DeviceID: "dev", ActionType: action}
	}
	allowed := func(st model.WorkflowStep) bool { return b.srv.stepAllowed(ctx, "", st, &user.ID) == nil }
	if !allowed(step("sleep")) || allowed(step("shutdown")) {
		t.Fatal("an operator may sleep a device, but not shut it down")
	}
	if err := b.store.SetUserRole(ctx, user.ID, model.RoleViewer); err != nil {
		t.Fatal(err)
	}
	if allowed(step("sleep")) {
		t.Fatal("the workflow kept the former role")
	}
	if err := errors.Join(b.store.SetUserRole(ctx, user.ID, model.RoleOperator), b.store.SetUserDisabled(ctx, user.ID, true)); err != nil {
		t.Fatal(err)
	}
	if allowed(step("ping_agent")) {
		t.Fatal("the workflow of a disabled person still runs")
	}
}

package client

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/vctr/compute-hub/services/agent/internal/config"
	"github.com/vctr/compute-hub/services/agent/internal/helper"
	"github.com/vctr/compute-hub/services/agent/internal/host"
	"github.com/vctr/compute-hub/services/agent/internal/posture"
)

var keysPath = filepath.Join("/home/ann", ".ssh", "authorized_keys")

const key1 = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIOMqqnkVzrm0SdG6UOoqKLsabgH5C9okWi0dh2l9GKJl"

func testSecurity(allow bool) (*security, *host.Fake) {
	f := &host.Fake{System: "linux", Files: map[string]string{keysPath: key1 + " mine\n"}}
	return &security{cfg: config.Config{AllowSSHKeys: allow}, logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		collector: &posture.Collector{Sys: f, Home: "/home/ann", User: "ann", Now: time.Now}}, f
}

func TestKeysNeedTheOptIn(t *testing.T) {
	ctx := context.Background()
	grant := json.RawMessage(`{"grants":[{"id":"k1","public_key":"` + key1 + `","label":"laptop"}]}`)
	s, f := testSecurity(false)
	if res := s.answer(ctx, "ssh_keys", grant); res["error"] == nil || strings.Contains(f.Files[keysPath], "Orbit") {
		t.Fatal("a key was added without the opt-in")
	}
	s, f = testSecurity(true)
	if res := s.answer(ctx, "ssh_keys", grant); res["error"] != nil {
		t.Fatal(res)
	}
	if !strings.HasPrefix(f.Files[keysPath], key1+" mine\n") || !strings.Contains(f.Files[keysPath], "orbit:k1 laptop") || f.Files[keysPath+".before-orbit"] != key1+" mine\n" {
		t.Fatalf("%q", f.Files)
	}
	s.cfg.AllowSSHKeys = false
	if res := s.answer(ctx, "ssh_keys", json.RawMessage(`{"grants":[]}`)); res["error"] != nil || f.Files[keysPath] != key1+" mine\n" {
		t.Fatal("revoking must always work", res, f.Files[keysPath])
	}
}

func TestOwnKeysAreNoBackup(t *testing.T) {
	s, f := testSecurity(true)
	delete(f.Files, keysPath)
	for _, grants := range []string{`[{"id":"k1","public_key":"` + key1 + `","label":"laptop"}]`, `[]`} {
		if res := s.answer(context.Background(), "ssh_keys", json.RawMessage(`{"grants":`+grants+`}`)); res["error"] != nil {
			t.Fatal(res)
		}
	}
	if old, ok := f.Files[keysPath+".before-orbit"]; ok {
		t.Fatalf("Orbit kept its own key as the file from before: %q", old)
	}
}

func TestCommandsPassUnchanged(t *testing.T) {
	s, _ := testSecurity(false)
	var got helper.Request
	s.call = func(_ context.Context, r helper.Request) (helper.Response, error) {
		got = r
		return helper.Response{Code: "bad_signature"}, nil
	}
	res := s.answer(context.Background(), "helper", json.RawMessage(`{"envelope":{"payload":"cGF5","signature":"c2ln"}}`))
	if res["response"].(helper.Response).Code != "bad_signature" || got.Op != "command" || got.Envelope.Payload != "cGF5" {
		t.Fatal(res, got)
	}
	if res := s.answer(context.Background(), "helper", json.RawMessage(`{}`)); res["error"] == nil {
		t.Fatal("an unsigned command was accepted")
	}
}

func TestReach(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/healthz" {
			w.WriteHeader(404)
		}
	}))
	if err := Reach(context.Background(), srv.URL+"/"); err != nil {
		t.Fatal(err)
	}
	srv.Close()
	if Reach(context.Background(), srv.URL) == nil {
		t.Fatal("reached a closed server")
	}
}

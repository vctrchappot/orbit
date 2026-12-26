package sessions

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"errors"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/vctr/compute-hub/services/core/internal/model"
	"golang.org/x/crypto/ssh"
)

func TestValidatePrivateHost(t *testing.T) {
	allowed := []string{"127.0.0.1", "192.168.1.42", "10.0.0.5", "100.64.0.12", "100.127.255.1"}
	for _, ip := range allowed {
		if _, err := ValidatePrivateHost(ip); err != nil {
			t.Fatalf("expected %s to be allowed, got %v", ip, err)
		}
	}
	blocked := []string{"", "8.8.8.8", "1.1.1.1", "100.128.0.1", "93.184.216.34"}
	for _, ip := range blocked {
		if _, err := ValidatePrivateHost(ip); err == nil {
			t.Fatalf("expected %q to be blocked", ip)
		}
	}
}

func TestBrokerOpenSSHAndTerminate(t *testing.T) {
	// Generate ephemeral host key and client key in memory.
	_, hostPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	hostSigner, err := ssh.NewSignerFromKey(hostPriv)
	if err != nil {
		t.Fatal(err)
	}
	clientPub, clientPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	sshClientPub, err := ssh.NewPublicKey(clientPub)
	if err != nil {
		t.Fatal(err)
	}
	pemBlock, err := ssh.MarshalPrivateKey(clientPriv, "")
	if err != nil {
		t.Fatal(err)
	}
	pemBytes := pem.EncodeToMemory(pemBlock)

	// Start in-process SSH server on loopback.
	serverCfg := &ssh.ServerConfig{
		PublicKeyCallback: func(c ssh.ConnMetadata, pub ssh.PublicKey) (*ssh.Permissions, error) {
			if c.User() == "vctr" && bytes.Equal(pub.Marshal(), sshClientPub.Marshal()) {
				return &ssh.Permissions{}, nil
			}
			return nil, io.ErrUnexpectedEOF
		},
	}
	serverCfg.AddHostKey(hostSigner)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	serve := func(conn net.Conn) {
		_, chans, reqs, err := ssh.NewServerConn(conn, serverCfg)
		if err != nil {
			return
		}
		go ssh.DiscardRequests(reqs)
		for newCh := range chans {
			if newCh.ChannelType() != "session" {
				_ = newCh.Reject(ssh.UnknownChannelType, "unknown")
				continue
			}
			ch, requests, err := newCh.Accept()
			if err != nil {
				return
			}
			go func() {
				defer ch.Close()
				for req := range requests {
					switch req.Type {
					case "pty-req", "window-change":
						_ = req.Reply(true, nil)
					case "shell":
						_ = req.Reply(true, nil)
						_, _ = io.WriteString(ch, "welcome-test\n")
						buf := make([]byte, 64)
						for {
							n, err := ch.Read(buf)
							if err != nil {
								return
							}
							_, _ = ch.Write(buf[:n])
						}
					default:
						_ = req.Reply(false, nil)
					}
				}
			}()
		}
	}
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go serve(conn)
		}
	}()

	signer, err := ParseSigner(string(pemBytes), "", "")
	if err != nil {
		t.Fatalf("ParseSigner failed: %v", err)
	}

	broker := NewBroker()
	port := ln.Addr().(*net.TCPAddr).Port
	refused := errors.New("not this key")
	if _, err := broker.OpenSSH(context.Background(), OpenConfig{Host: "127.0.0.1", Port: port, Username: "vctr", Signer: signer}); err == nil {
		t.Fatal("connected without a host key check")
	}
	if _, err := broker.OpenSSH(context.Background(), OpenConfig{Host: "127.0.0.1", Port: port, Username: "vctr", Signer: signer,
		CheckHostKey: func(string) error { return refused }}); !errors.Is(err, refused) {
		t.Fatalf("a refused host key: %v", err)
	}
	live, err := broker.OpenSSH(context.Background(), OpenConfig{
		SessionID: "ses_test",
		Host:      "127.0.0.1",
		Port:      port,
		Username:  "vctr",
		Signer:    signer,
		Cols:      80,
		Rows:      24,
		IdleTTL:   2 * time.Minute,
		MaxTTL:    5 * time.Minute,

		CheckHostKey: func(string) error { return nil },
	})
	if err != nil {
		t.Fatalf("OpenSSH failed: %v", err)
	}
	defer live.Close()

	if !strings.HasPrefix(live.HostKeyFP, "SHA256:") {
		t.Fatalf("expected SHA256 host key fingerprint, got %q", live.HostKeyFP)
	}
	if broker.ActiveCount() != 1 {
		t.Fatalf("expected 1 active session, got %d", broker.ActiveCount())
	}

	buf := make([]byte, 64)
	n, err := live.Stdout().Read(buf)
	if err != nil || !strings.Contains(string(buf[:n]), "welcome-test") {
		t.Fatalf("expected banner, got %q err=%v", string(buf[:n]), err)
	}

	if _, err := live.Write([]byte("ping\n")); err != nil {
		t.Fatalf("write failed: %v", err)
	}
	n, err = live.Stdout().Read(buf)
	if err != nil || !strings.Contains(string(buf[:n]), "ping") {
		t.Fatalf("expected echo, got %q err=%v", string(buf[:n]), err)
	}

	if err := live.Resize(120, 40); err != nil {
		t.Fatalf("resize failed: %v", err)
	}

	if !broker.Terminate("ses_test") {
		t.Fatal("expected Terminate to return true")
	}
	if broker.ActiveCount() != 0 {
		t.Fatalf("expected 0 active sessions after terminate, got %d", broker.ActiveCount())
	}
}

func TestBuildRemoteDesktopLaunchers(t *testing.T) {
	dev := model.Device{
		OS:          "windows",
		TailscaleIP: "100.64.0.15",
		Services: []model.Service{
			{ID: "ssh", Status: "running"},
			{ID: "sunshine", Status: "running"},
		},
	}
	launchers := BuildRemoteDesktopLaunchers(dev)
	if len(launchers) != 3 {
		t.Fatalf("expected 3 launchers (ssh, rdp, moonlight), got %d", len(launchers))
	}
	if launchers[1].Kind != "rdp" || !strings.Contains(launchers[1].RDPProfile, "100.64.0.15") {
		t.Fatalf("unexpected RDP launcher: %+v", launchers[1])
	}
	if launchers[2].Kind != "moonlight" || !launchers[2].Available {
		t.Fatalf("expected available moonlight launcher: %+v", launchers[2])
	}
}

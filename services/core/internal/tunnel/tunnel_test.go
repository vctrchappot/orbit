package tunnel

import (
	"context"
	"io"
	"net"
	"testing"
	"time"
)

func echo(context.Context) (io.ReadWriteCloser, error) {
	a, b := net.Pipe()
	go func() { _, _ = io.Copy(b, b); b.Close() }()
	return a, nil
}

func TestTunnelOnlyServesItsClient(t *testing.T) {
	m := &Manager{Host: "127.0.0.1"}
	for name, tc := range map[string]struct {
		client string
		ok     bool
	}{"owner": {"127.0.0.1", true}, "stranger": {"100.64.0.9", false}} {
		tun, err := m.Open(Tunnel{ID: name, ClientIP: tc.client}, time.Minute, echo, nil)
		if err != nil {
			t.Fatal(err)
		}
		c, err := net.Dial("tcp", tun.Address)
		if err != nil {
			t.Fatal(err)
		}
		_ = c.SetDeadline(time.Now().Add(2 * time.Second))
		_, _ = c.Write([]byte("hi"))
		buf := make([]byte, 2)
		_, err = io.ReadFull(c, buf)
		if (err == nil && string(buf) == "hi") != tc.ok {
			t.Errorf("%s: %q %v", name, buf, err)
		}
		c.Close()
		if !m.Close(name) || m.Close(name) {
			t.Error("close")
		}
		time.Sleep(20 * time.Millisecond)
		if _, err := net.Dial("tcp", tun.Address); err == nil {
			t.Errorf("%s: listener still open", name)
		}
	}
}

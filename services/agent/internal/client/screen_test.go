package client

import (
	"net"
	"testing"
	"time"
)

func TestScreenProbe(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	p := &screenProbe{address: l.Addr().String()}
	if !p.Ready() {
		t.Fatal("listening server not detected")
	}
	l.Close()
	if !p.Ready() {
		t.Fatal("result should be cached")
	}
	p.at = time.Time{}
	if p.Ready() {
		t.Fatal("closed server still reported")
	}
}

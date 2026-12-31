package client

import (
	"net"
	"sync"
	"time"
)

// vncAddress is where the dashboard's screen view connects on the device.
const (
	vncAddress = "127.0.0.1:5900"
	vncPort    = 5900
)

// screenProbe says whether screen sharing answers. It dials at most every 30s,
// because macOS starts its screen sharing service on each connection.
type screenProbe struct {
	address string
	mu      sync.Mutex
	at      time.Time
	ready   bool
}

func (p *screenProbe) Ready() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if time.Since(p.at) >= 30*time.Second {
		conn, err := net.DialTimeout("tcp", p.address, 500*time.Millisecond)
		if err == nil {
			_ = conn.Close()
		}
		p.at, p.ready = time.Now(), err == nil
	}
	return p.ready
}

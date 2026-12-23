// Package tunnel publishes a device port on a temporary listener of the control
// plane, reachable only inside the tailnet and only from the client that asked.
package tunnel

import (
	"context"
	"errors"
	"io"
	"net"
	"sort"
	"strconv"
	"sync"
	"sync/atomic"
	"time"
)

const (
	MaxTTL        = 8 * time.Hour
	DefaultTTL    = time.Hour
	maxTunnels    = 16
	maxPerTunnel  = 32
	dialTimeLimit = 20 * time.Second
)

// Dial opens one connection to the device port.
type Dial func(ctx context.Context) (io.ReadWriteCloser, error)

type Tunnel struct {
	ID         string    `json:"id"`
	DeviceID   string    `json:"device_id"`
	DeviceName string    `json:"device_name"`
	Port       int       `json:"port"`
	Address    string    `json:"address"`
	ClientIP   string    `json:"client_ip"`
	CreatedBy  string    `json:"created_by"`
	ExpiresAt  time.Time `json:"expires_at"`
	Active     int       `json:"active_connections"`
}

type entry struct {
	info   Tunnel
	active atomic.Int32
	cancel context.CancelFunc
}

type Manager struct {
	// Host is the address listeners bind to: the server's tailnet address, or
	// loopback when it has none.
	Host string

	mu      sync.Mutex
	entries map[string]*entry
}

var tailnet = &net.IPNet{IP: net.IPv4(100, 64, 0, 0), Mask: net.CIDRMask(10, 32)}

// DefaultHost returns this machine's Tailscale IPv4 address, else loopback.
func DefaultHost() string {
	addrs, _ := net.InterfaceAddrs()
	for _, a := range addrs {
		if n, ok := a.(*net.IPNet); ok {
			if ip := n.IP.To4(); ip != nil && tailnet.Contains(ip) {
				return ip.String()
			}
		}
	}
	return "127.0.0.1"
}

// Open listens on a random port and forwards accepted connections with dial.
// Only spec.ClientIP may connect.
func (m *Manager) Open(spec Tunnel, ttl time.Duration, dial Dial, onClose func(Tunnel)) (Tunnel, error) {
	if ttl <= 0 {
		ttl = DefaultTTL
	}
	ttl = min(ttl, MaxTTL)
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.entries == nil {
		m.entries = map[string]*entry{}
	}
	if len(m.entries) >= maxTunnels {
		return Tunnel{}, errors.New("too many open tunnels; close one first")
	}
	ln, err := net.Listen("tcp", net.JoinHostPort(m.Host, "0"))
	if err != nil {
		return Tunnel{}, err
	}
	spec.Address = ln.Addr().String()
	spec.ExpiresAt = time.Now().UTC().Add(ttl)
	ctx, cancel := context.WithTimeout(context.Background(), ttl)
	e := &entry{info: spec, cancel: cancel}
	m.entries[spec.ID] = e

	go func() {
		<-ctx.Done()
		_ = ln.Close()
		m.mu.Lock()
		delete(m.entries, spec.ID)
		m.mu.Unlock()
		if onClose != nil {
			onClose(e.info)
		}
	}()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			host, _, _ := net.SplitHostPort(c.RemoteAddr().String())
			if !sameClient(host, spec.ClientIP) || e.active.Load() >= maxPerTunnel {
				_ = c.Close()
				continue
			}
			e.active.Add(1)
			go func() {
				defer e.active.Add(-1)
				forward(ctx, c, dial)
			}()
		}
	}()
	return spec, nil
}

func sameClient(got, want string) bool {
	g, w := net.ParseIP(got), net.ParseIP(want)
	if g == nil || w == nil {
		return false
	}
	return g.Equal(w) || (g.IsLoopback() && w.IsLoopback())
}

func forward(ctx context.Context, c net.Conn, dial Dial) {
	defer c.Close()
	dctx, cancel := context.WithTimeout(ctx, dialTimeLimit)
	remote, err := dial(dctx)
	cancel()
	if err != nil {
		return
	}
	defer remote.Close()
	done := make(chan struct{}, 2)
	go func() { _, _ = io.Copy(remote, c); done <- struct{}{} }()
	go func() { _, _ = io.Copy(c, remote); done <- struct{}{} }()
	select {
	case <-done:
	case <-ctx.Done():
	}
}

// List returns the open tunnels, soonest expiry first.
func (m *Manager) List() []Tunnel {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []Tunnel{}
	for _, e := range m.entries {
		t := e.info
		t.Active = int(e.active.Load())
		out = append(out, t)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ExpiresAt.Before(out[j].ExpiresAt) })
	return out
}

// Close ends a tunnel and its connections. It reports whether it existed.
func (m *Manager) Close(id string) bool {
	m.mu.Lock()
	e := m.entries[id]
	delete(m.entries, id)
	m.mu.Unlock()
	if e != nil {
		e.cancel()
	}
	return e != nil
}

// CloseDevice ends every tunnel to a device.
func (m *Manager) CloseDevice(deviceID string) {
	for _, t := range m.List() {
		if t.DeviceID == deviceID {
			m.Close(t.ID)
		}
	}
}

// PortString is the listening port, for building client commands.
func (t Tunnel) PortString() string {
	_, p, err := net.SplitHostPort(t.Address)
	if err != nil {
		return strconv.Itoa(t.Port)
	}
	return p
}

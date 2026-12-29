package workloads

import (
	"errors"
	"io"
	"net"
	"net/netip"
	"sync"
	"time"
)

// Everybody who may come in can hold connections open, so they are limited.
const (
	tcpPerClient = 64
	tcpPerPort   = 256
)

// tcpDoor is one open port for TCP.
type tcpDoor struct {
	*door
	listeners []net.Listener
	talks     map[*net.TCPConn]netip.Addr
}

func (d *tcpDoor) close() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.closed = true
	for _, l := range d.listeners {
		_ = l.Close()
	}
	for c := range d.talks {
		_ = c.Close()
	}
}

func (d *tcpDoor) accept(l net.Listener, at netip.Addr) {
	for {
		c, err := l.Accept()
		if errors.Is(err, net.ErrClosed) {
			return
		}
		if err != nil {
			// Such as too many open files. A broken socket is opened again by the next check.
			var timeout net.Error
			if !errors.As(err, &timeout) || !timeout.Timeout() {
				d.broken.Store(true)
			}
			time.Sleep(100 * time.Millisecond)
			continue
		}
		outer := c.(*net.TCPConn)
		from, _ := netip.ParseAddrPort(outer.RemoteAddr().String())
		client := from.Addr().Unmap()
		if !d.admits(at, client) || !d.enter(outer, client) {
			_ = outer.SetLinger(0) // no trace of a conversation that never was
			_ = outer.Close()
			continue
		}
		go d.pass(outer)
	}
}

func (d *tcpDoor) enter(c *net.TCPConn, client netip.Addr) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	same := 0
	for _, a := range d.talks {
		if a == client {
			same++
		}
	}
	if d.closed {
		return false
	}
	if same >= tcpPerClient || len(d.talks) >= tcpPerPort {
		d.full("TCP connections", len(d.talks), same)
		return false
	}
	d.talks[c] = client
	return true
}

// pass connects the client with the workload until both are done.
func (d *tcpDoor) pass(outer *net.TCPConn) {
	defer func() {
		_ = outer.Close()
		d.mu.Lock()
		delete(d.talks, outer)
		d.mu.Unlock()
	}()
	conn, err := net.DialTimeout("tcp4", (&net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: d.way.Host}).String(), 5*time.Second)
	if err != nil {
		return
	}
	inner := conn.(*net.TCPConn)
	defer inner.Close()
	var both sync.WaitGroup
	stream := func(to, from *net.TCPConn) {
		if _, err := io.Copy(to, from); err != nil {
			// One side is gone: the other must not wait for it.
			_ = to.Close()
			_ = from.Close()
			return
		}
		_ = to.CloseWrite() // it may still have something to say
	}
	both.Go(func() { stream(inner, outer) })
	both.Go(func() { stream(outer, inner) })
	both.Wait()
}

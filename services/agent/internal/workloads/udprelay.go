package workloads

// Tailscale's "serve" only passes on TCP. This does the same for UDP: packets that
// come in through Tailscale go to a workload's loopback port, and the answers go
// back to whoever sent them. It runs in the management agent, without any special
// rights. The workload account cannot reach the tailnet and does not need to.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net"
	"net/netip"
	"os"
	"slices"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

const (
	// udpIdle ends a conversation when the client says nothing for this long.
	udpIdle = 2 * time.Minute
	// Everybody who can send packets can start conversations, so they are limited.
	// Every one has its own port and buffer.
	// A client that is at its limit loses its quietest conversation for a new one
	// once that one was silent for udpQuiet: programs often ask from a new port
	// every time, such as a list of servers that refreshes itself.
	udpPerClient = 32
	udpQuiet     = 10 * time.Second
	udpPerPort   = 256
	udpInTotal   = 512
	udpPacket    = 64 << 10
	udpCheck     = 15 * time.Second
)

// Relay keeps the UDP ports of workloads open to the tailnet.
type Relay struct {
	path   string // the saved list; empty keeps none
	logger *slog.Logger
	idle   time.Duration
	quiet  time.Duration
	// find looks for the network interface that has an address of the tailnet.
	find func(netip.Addr) (name string, index int, err error)
	// listen opens a socket that only takes what comes in through that interface.
	listen func(name string, at netip.AddrPort) (*net.UDPConn, error)

	mu     sync.Mutex
	addrs  []netip.Addr // of this device on the tailnet
	wanted []Access
	open   map[int]*udpDoor // by the port that people use
	total  atomic.Int64
}

// NewRelay remembers its ports in path, so that they are open again after a
// restart also while the control plane is away.
func NewRelay(path string, logger *slog.Logger) *Relay {
	return &Relay{path: path, logger: logger, idle: udpIdle, quiet: udpQuiet, find: interfaceOf, listen: listenOn, open: map[int]*udpDoor{}}
}

// Set opens exactly these ports on the addresses and closes all others.
func (r *Relay) Set(addrs []netip.Addr, ways []Access) []PortResult {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.addrs, r.wanted = slices.Clone(addrs), slices.Clone(ways)
	if r.path != "" {
		if err := writeJSON(r.path, r.wanted); err != nil {
			r.logger.Warn("the open UDP ports could not be saved", "error", err)
		}
	}
	return r.apply()
}

func (r *Relay) apply() []PortResult {
	results := []PortResult{}
	keep := map[int]bool{}
	for _, w := range r.wanted {
		res := PortResult{Port: w.Port, Protocol: UDP}
		if err := r.openDoor(w); err != nil {
			res.Error = err.Error()
		} else {
			keep[w.Port] = true
		}
		results = append(results, res)
	}
	for port, d := range r.open {
		if !keep[port] {
			d.close()
			delete(r.open, port)
		}
	}
	return results
}

func (r *Relay) openDoor(w Access) error {
	if !between(w.Host, PortMin, PortMax) || !between(w.Port, 1024, 65535) || w.Web {
		return errors.New("This port is not allowed for workloads")
	}
	if len(r.addrs) == 0 {
		return errors.New("Tailscale has no address on this device")
	}
	at := make(map[netip.Addr]int, len(r.addrs))
	names := map[netip.Addr]string{}
	for _, a := range r.addrs {
		name, index, err := r.find(a)
		if err != nil {
			return err
		}
		at[a], names[a] = index, name
	}
	if d := r.open[w.Port]; d != nil {
		if d.host == w.Host && maps.Equal(d.at, at) && !d.broken.Load() {
			return nil
		}
		d.close()
		delete(r.open, w.Port)
	}
	d := &udpDoor{relay: r, host: w.Host, at: at, talks: map[netip.AddrPort]*udpTalk{}}
	for _, a := range r.addrs {
		conn, err := r.listen(names[a], netip.AddrPortFrom(a, uint16(w.Port)))
		if err != nil {
			d.close()
			if errors.Is(err, syscall.EADDRINUSE) {
				return fmt.Errorf("UDP port %d is already used by another program on this device", w.Port)
			}
			return fmt.Errorf("UDP port %d could not be opened: %w", w.Port, err)
		}
		d.conns = append(d.conns, conn)
	}
	for _, conn := range d.conns {
		go d.receive(conn)
	}
	r.open[w.Port] = d
	return nil
}

// Listed says what is open, in the words of the security report.
func (r *Relay) Listed() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := []string{}
	for _, port := range slices.Sorted(maps.Keys(r.open)) {
		out = append(out, fmt.Sprintf("%d/udp → 127.0.0.1:%d", port, r.open[port].host))
	}
	return out
}

// Keep restores the saved ports and holds them open: when Tailscale restarts, its
// interface is a new one and the old sockets hear nothing any more. addresses asks
// Tailscale for its addresses.
func (r *Relay) Keep(ctx context.Context, addresses func(context.Context) ([]netip.Addr, error)) {
	r.mu.Lock()
	if raw, err := os.ReadFile(r.path); err == nil && r.wanted == nil {
		_ = json.Unmarshal(raw, &r.wanted)
	}
	r.mu.Unlock()
	tick := time.NewTicker(udpCheck)
	defer tick.Stop()
	for {
		if !r.settled() {
			if addrs, err := addresses(ctx); err == nil {
				r.mu.Lock()
				r.addrs = addrs
				for _, res := range r.apply() {
					if res.Error != "" {
						r.logger.Warn("a UDP port is not open", "port", res.Port, "error", res.Error)
					}
				}
				r.mu.Unlock()
			}
		}
		select {
		case <-ctx.Done():
			r.mu.Lock()
			for port, d := range r.open {
				d.close()
				delete(r.open, port)
			}
			r.mu.Unlock()
			return
		case <-tick.C:
		}
	}
}

// settled reports whether all wanted ports are open on the present interface.
func (r *Relay) settled() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, w := range r.wanted {
		d := r.open[w.Port]
		if d == nil || d.host != w.Host || d.broken.Load() {
			return false
		}
		for a, index := range d.at {
			if _, now, err := r.find(a); err != nil || now != index {
				return false
			}
		}
	}
	return true
}

// udpDoor is one open port.
type udpDoor struct {
	relay  *Relay
	host   int
	at     map[netip.Addr]int // address -> index of its interface
	conns  []*net.UDPConn
	broken atomic.Bool

	mu     sync.Mutex
	closed bool
	talks  map[netip.AddrPort]*udpTalk
	warned time.Time
}

// udpTalk is the conversation with one client. The workload sees a port of its
// own for each, as it would behind any router.
type udpTalk struct {
	inner *net.UDPConn
	heard atomic.Int64 // when the client last said something
}

func (d *udpDoor) close() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.closed = true
	for _, c := range d.conns {
		_ = c.Close()
	}
	for _, t := range d.talks {
		_ = t.inner.Close()
	}
}

func (d *udpDoor) receive(outer *net.UDPConn) {
	buf := make([]byte, udpPacket)
	for {
		n, from, err := outer.ReadFromUDPAddrPort(buf)
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return
			}
			if passing(err) {
				continue // an answer that did not arrive, not the end
			}
			d.broken.Store(true) // the next check opens it again
			return
		}
		if t := d.talk(outer, from); t != nil {
			// UDP makes no promises: what a stopped workload misses is lost.
			_, _ = t.inner.Write(buf[:n])
		}
	}
}

// passing are errors that ICMP reports about an earlier packet.
func passing(err error) bool {
	for _, e := range []error{syscall.ECONNREFUSED, syscall.ECONNRESET, syscall.EHOSTUNREACH, syscall.ENETUNREACH, syscall.EMSGSIZE} {
		if errors.Is(err, e) {
			return true
		}
	}
	return false
}

func (d *udpDoor) talk(outer *net.UDPConn, from netip.AddrPort) *udpTalk {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return nil
	}
	now := time.Now()
	if t := d.talks[from]; t != nil {
		t.heard.Store(now.UnixNano())
		return t
	}
	same := 0
	var quietest netip.AddrPort
	for a, t := range d.talks {
		if a.Addr() == from.Addr() {
			if same++; same == 1 || t.heard.Load() < d.talks[quietest].heard.Load() {
				quietest = a
			}
		}
	}
	if same >= udpPerClient && now.Sub(time.Unix(0, d.talks[quietest].heard.Load())) >= d.relay.quiet {
		_ = d.talks[quietest].inner.Close() // its answer() tidies up
		delete(d.talks, quietest)
		same--
	}
	if same >= udpPerClient || len(d.talks) >= udpPerPort || d.relay.total.Load() >= udpInTotal {
		if now.Sub(d.warned) > time.Minute {
			d.warned = now
			d.relay.logger.Warn("too many UDP conversations; new ones are ignored", "host_port", d.host, "open", len(d.talks), "of_this_client", same)
		}
		return nil
	}
	inner, err := net.DialUDP("udp4", nil, &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: d.host})
	if err != nil {
		return nil
	}
	t := &udpTalk{inner: inner}
	t.heard.Store(now.UnixNano())
	d.talks[from] = t
	d.relay.total.Add(1)
	go d.answer(outer, from, t)
	return t
}

// answer sends what the workload says to the client until that one is silent.
func (d *udpDoor) answer(outer *net.UDPConn, to netip.AddrPort, t *udpTalk) {
	defer func() {
		_ = t.inner.Close()
		d.mu.Lock()
		if d.talks[to] == t {
			delete(d.talks, to)
		}
		d.mu.Unlock()
		d.relay.total.Add(-1)
	}()
	buf := make([]byte, udpPacket)
	for {
		end := time.Unix(0, t.heard.Load()).Add(d.relay.idle)
		if !time.Now().Before(end) {
			return
		}
		_ = t.inner.SetReadDeadline(end)
		n, err := t.inner.Read(buf)
		switch {
		case err == nil:
			_, _ = outer.WriteToUDPAddrPort(buf[:n], to)
		case errors.Is(err, os.ErrDeadlineExceeded) || passing(err):
			// Maybe the client spoke meanwhile, or the workload is just starting.
		default:
			return
		}
	}
}

// interfaceOf finds the interface that has the address.
func interfaceOf(a netip.Addr) (string, int, error) {
	list, err := net.Interfaces()
	if err != nil {
		return "", 0, errors.New("the network interfaces could not be read")
	}
	for _, i := range list {
		addrs, _ := i.Addrs()
		for _, x := range addrs {
			if p, err := netip.ParsePrefix(x.String()); err == nil && p.Addr().Unmap() == a {
				return i.Name, i.Index, nil
			}
		}
	}
	return "", 0, errors.New("UDP needs Tailscale's own network interface, which this device does not have")
}

// listenOn takes packets only from the interface of that name. The address alone
// would not be enough: Linux also accepts packets for it that a neighbour on the
// home network sends.
func listenOn(name string, at netip.AddrPort) (*net.UDPConn, error) {
	conf := net.ListenConfig{Control: func(_, _ string, raw syscall.RawConn) error {
		var bindErr error
		if err := raw.Control(func(fd uintptr) { bindErr = bindToInterface(fd, name) }); err != nil {
			return err
		}
		return bindErr
	}}
	conn, err := conf.ListenPacket(context.Background(), "udp", at.String())
	if err != nil {
		return nil, err
	}
	udp := conn.(*net.UDPConn)
	_ = udp.SetReadBuffer(1 << 20) // the system gives what it allows
	return udp, nil
}

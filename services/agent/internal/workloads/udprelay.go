package workloads

// Tailscale's "serve" only passes on TCP. This does the same for UDP: packets that
// come in through Tailscale go to a workload's loopback port, and the answers go
// back to whoever sent them. It runs in the management agent, without any special
// rights. The workload account cannot reach the tailnet and does not need to.
//
// A second relay does it for the device's own network, for the ports that an
// administrator opened there: see home.go. That one passes on TCP too.

import (
	"cmp"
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

// Relay keeps ports of workloads open on some of the device's addresses.
type Relay struct {
	path   string // the saved list; empty keeps none
	logger *slog.Logger
	idle   time.Duration
	quiet  time.Duration
	// find looks for the network interface that has an address of the tailnet.
	find func(netip.Addr) (name string, index int, err error)
	// listen opens a socket that only takes what comes in through that interface.
	listen    func(name string, at netip.AddrPort) (*net.UDPConn, error)
	listenTCP func(name string, at netip.AddrPort) (net.Listener, error)
	// lacks is what people read when the device has no address for a port.
	lacks string
	// pick leaves out addresses that a port must not be open on, and admit clients
	// that may not come in. Without them, all may.
	pick  func(Access, []netip.Addr) []netip.Addr
	admit func(w Access, at, client netip.Addr) bool
	// permit is asked again for ports from the saved list.
	permit func(Access) bool
	// moved reports whether the device has other addresses than before.
	moved func(context.Context) bool

	mu     sync.Mutex
	addrs  []netip.Addr // of this device
	wanted []Access
	open   map[Door]relayed // by the port that people use
	total  atomic.Int64
}

// relayed is one open port.
type relayed interface {
	base() *door
	close()
}

// door is what TCP and UDP ports have in common.
type door struct {
	relay  *Relay
	way    Access
	at     map[netip.Addr]int // address -> index of its interface
	broken atomic.Bool

	mu     sync.Mutex
	closed bool
	warned time.Time
}

func (d *door) base() *door { return d }

func (d *door) admits(at, client netip.Addr) bool {
	return d.relay.admit == nil || d.relay.admit(d.way, at, client.Unmap().WithZone(""))
}

// full notes that somebody was turned away. The caller holds the lock.
func (d *door) full(what string, open, same int) {
	if now := time.Now(); now.Sub(d.warned) > time.Minute {
		d.warned = now
		d.relay.logger.Warn("too many "+what+"; new ones are ignored", "host_port", d.way.Host, "open", open, "of_this_client", same)
	}
}

// NewRelay remembers its ports in path, so that they are open again after a
// restart also while the control plane is away.
func NewRelay(path string, logger *slog.Logger) *Relay {
	return &Relay{path: path, logger: logger, idle: udpIdle, quiet: udpQuiet, find: interfaceOf, listen: listenOn, listenTCP: listenTCPOn,
		lacks: "Tailscale has no address on this device", open: map[Door]relayed{}}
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
	keep := map[Door]bool{}
	for _, w := range r.wanted {
		res := PortResult{Port: w.Port, Protocol: w.Protocol}
		if err := r.openDoor(w); err != nil {
			res.Error = err.Error()
		} else {
			keep[w.Door()] = true
		}
		results = append(results, res)
	}
	for at, d := range r.open {
		if !keep[at] {
			d.close()
			delete(r.open, at)
		}
	}
	return results
}

func (r *Relay) addrsFor(w Access) []netip.Addr {
	if r.pick == nil {
		return r.addrs
	}
	return r.pick(w, r.addrs)
}

func (r *Relay) openDoor(w Access) error {
	if !between(w.Host, PortMin, PortMax) || !between(w.Port, 1024, 65535) || w.Web && w.Protocol == UDP {
		return errors.New("This port is not allowed for workloads")
	}
	addrs := r.addrsFor(w)
	if len(addrs) == 0 {
		return errors.New(r.lacks)
	}
	at := make(map[netip.Addr]int, len(addrs))
	names := map[netip.Addr]string{}
	for _, a := range addrs {
		name, index, err := r.find(a)
		if err != nil {
			return err
		}
		at[a], names[a] = index, name
	}
	if old := r.open[w.Door()]; old != nil {
		d := old.base()
		if d.way.Host == w.Host && d.way.Reach == w.Reach && maps.Equal(d.at, at) && !d.broken.Load() {
			return nil
		}
		old.close()
		delete(r.open, w.Door())
	}
	base := door{relay: r, way: w, at: at}
	failed := func(kind string, err error) error {
		if errors.Is(err, syscall.EADDRINUSE) {
			return fmt.Errorf("%s port %d is already used by another program on this device", kind, w.Port)
		}
		return fmt.Errorf("%s port %d could not be opened: %w", kind, w.Port, err)
	}
	if w.Protocol != UDP {
		d := &tcpDoor{door: &base, talks: map[*net.TCPConn]netip.Addr{}}
		for _, a := range addrs {
			l, err := r.listenTCP(names[a], netip.AddrPortFrom(a, uint16(w.Port)))
			if err != nil {
				d.close()
				return failed("TCP", err)
			}
			d.listeners = append(d.listeners, l)
		}
		for i, l := range d.listeners {
			go d.accept(l, addrs[i])
		}
		r.open[w.Door()] = d
		return nil
	}
	d := &udpDoor{door: &base, talks: map[netip.AddrPort]*udpTalk{}}
	for _, a := range addrs {
		conn, err := r.listen(names[a], netip.AddrPortFrom(a, uint16(w.Port)))
		if err != nil {
			d.close()
			return failed("UDP", err)
		}
		d.conns = append(d.conns, conn)
	}
	for i, conn := range d.conns {
		go d.receive(conn, addrs[i])
	}
	r.open[w.Door()] = d
	return nil
}

// Listed says what is open, in the words of the security report.
func (r *Relay) Listed() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := []string{}
	doors := slices.SortedFunc(maps.Keys(r.open), func(a, b Door) int {
		return cmp.Or(cmp.Compare(a.Port, b.Port), cmp.Compare(a.Protocol, b.Protocol))
	})
	for _, at := range doors {
		out = append(out, fmt.Sprintf("%d/%s → 127.0.0.1:%d", at.Port, cmp.Or(at.Protocol, "tcp"), r.open[at].base().way.Host))
	}
	return out
}

// Open are the ports that are open now.
func (r *Relay) Open() []Access {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := []Access{}
	for _, d := range r.open {
		out = append(out, d.base().way)
	}
	return out
}

// Keep restores the saved ports and holds them open: when Tailscale restarts, its
// interface is a new one and the old sockets hear nothing any more. addresses asks
// for the present addresses, which Tailscale or a router can change.
func (r *Relay) Keep(ctx context.Context, addresses func(context.Context) ([]netip.Addr, error)) {
	r.mu.Lock()
	if raw, err := os.ReadFile(r.path); err == nil && r.wanted == nil {
		_ = json.Unmarshal(raw, &r.wanted)
		if r.permit != nil {
			r.wanted = slices.DeleteFunc(r.wanted, func(w Access) bool { return !r.permit(w) })
		}
	}
	r.mu.Unlock()
	tick := time.NewTicker(udpCheck)
	defer tick.Stop()
	for {
		if !r.settled() || r.moved != nil && r.moved(ctx) {
			if addrs, err := addresses(ctx); err == nil {
				r.mu.Lock()
				r.addrs = addrs
				for _, res := range r.apply() {
					if res.Error != "" {
						r.logger.Warn("a port of a workload is not open", "port", res.Port, "protocol", cmp.Or(res.Protocol, "tcp"), "error", res.Error)
					}
				}
				r.mu.Unlock()
			}
		}
		select {
		case <-ctx.Done():
			r.mu.Lock()
			for at, d := range r.open {
				d.close()
				delete(r.open, at)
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
		open := r.open[w.Door()]
		if open == nil || open.base().way.Host != w.Host || open.base().broken.Load() {
			return false
		}
		for a, index := range open.base().at {
			if _, now, err := r.find(a); err != nil || now != index {
				return false
			}
		}
	}
	return true
}

// udpDoor is one open port for UDP.
type udpDoor struct {
	*door
	conns []*net.UDPConn
	talks map[netip.AddrPort]*udpTalk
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

func (d *udpDoor) receive(outer *net.UDPConn, at netip.Addr) {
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
		if !d.admits(at, from.Addr()) {
			continue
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
	// The quietest conversation of this client, and of all.
	var own, any netip.AddrPort
	quieter := func(a, than netip.AddrPort) bool { return d.talks[a].heard.Load() < d.talks[than].heard.Load() }
	for a := range d.talks {
		if a.Addr() == from.Addr() {
			if same++; same == 1 || quieter(a, own) {
				own = a
			}
		}
		if !any.IsValid() || quieter(a, any) {
			any = a
		}
	}
	replace := func(a netip.AddrPort) bool {
		t := d.talks[a]
		if t == nil || now.Sub(time.Unix(0, t.heard.Load())) < d.relay.quiet {
			return false
		}
		_ = t.inner.Close() // its answer() tidies up
		delete(d.talks, a)
		return true
	}
	ok := true
	if same >= udpPerClient {
		ok = replace(own)
	} else if len(d.talks) >= udpPerPort || d.relay.total.Load() >= udpInTotal {
		// Anybody can send packets with made-up addresses. Players are never quiet,
		// so that such conversations go first.
		ok = replace(any)
	}
	if !ok {
		d.full("UDP conversations", len(d.talks), same)
		return nil
	}
	inner, err := net.DialUDP("udp4", nil, &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: d.way.Host})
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

func onlyFrom(name string) *net.ListenConfig {
	return &net.ListenConfig{Control: func(_, _ string, raw syscall.RawConn) error {
		var bindErr error
		if err := raw.Control(func(fd uintptr) { bindErr = bindToInterface(fd, name) }); err != nil {
			return err
		}
		return bindErr
	}}
}

func listenTCPOn(name string, at netip.AddrPort) (net.Listener, error) {
	return onlyFrom(name).Listen(context.Background(), "tcp", at.String())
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
	if tailnetRange.Contains(a) || a.Is6() {
		return "", 0, errors.New("UDP needs Tailscale's own network interface, which this device does not have")
	}
	return "", 0, errors.New("the device has another address by now")
}

// listenOn takes packets only from the interface of that name. The address alone
// would not be enough: Linux also accepts packets for it that a neighbour on the
// home network sends.
func listenOn(name string, at netip.AddrPort) (*net.UDPConn, error) {
	conn, err := onlyFrom(name).ListenPacket(context.Background(), "udp", at.String())
	if err != nil {
		return nil, err
	}
	udp := conn.(*net.UDPConn)
	_ = udp.SetReadBuffer(1 << 20) // the system gives what it allows
	return udp, nil
}

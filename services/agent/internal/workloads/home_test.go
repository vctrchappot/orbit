package workloads

import (
	"context"
	"io"
	"log/slog"
	"net"
	"net/netip"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// tcpServer answers everything until the client is done, then says goodbye.
func tcpServer(t *testing.T) int {
	t.Helper()
	for port := PortMax; port >= PortMin; port-- {
		l, err := net.Listen("tcp4", (&net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: port}).String())
		if err != nil {
			continue
		}
		t.Cleanup(func() { _ = l.Close() })
		go func() {
			for {
				c, err := l.Accept()
				if err != nil {
					return
				}
				go func() {
					defer c.Close()
					_, _ = io.Copy(c, c)
					_, _ = c.Write([]byte("bye"))
				}()
			}
		}()
		return port
	}
	t.Fatal("no free port")
	return 0
}

func freeTCP(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

// newTestHome plays a home network on the loopback interface.
func newTestHome(t *testing.T, path, allowed string) *Home {
	h := NewHome(path, allowed, func(context.Context) []netip.Prefix { return []netip.Prefix{netip.MustParsePrefix("127.0.0.1/8")} },
		slog.New(slog.NewTextHandler(io.Discard, nil)))
	h.find = func(netip.Addr) (string, int, error) { return "lo", 1, nil }
	h.listen = func(_ string, at netip.AddrPort) (*net.UDPConn, error) {
		return net.ListenUDP("udp", net.UDPAddrFromAddrPort(at))
	}
	h.listenTCP = func(_ string, at netip.AddrPort) (net.Listener, error) { return net.Listen("tcp", at.String()) }
	h.pick = nil
	h.admit = nil
	t.Cleanup(func() { h.Set(nil, nil) })
	return h
}

func shout(t *testing.T, port int, text string) (string, error) {
	t.Helper()
	c, err := net.DialTimeout("tcp4", (&net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: port}).String(), time.Second)
	if err != nil {
		return "", err
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(3 * time.Second))
	_, _ = c.Write([]byte(text))
	_ = c.(*net.TCPConn).CloseWrite()
	raw, err := io.ReadAll(c)
	return string(raw), err
}

func TestHomePassesOnBothProtocols(t *testing.T) {
	udp, _ := udpServer(t)
	tcp, port := tcpServer(t), freeTCP(t)
	h := newTestHome(t, "", ReachHome)
	ways := []Access{{Name: "Game", Port: port, Host: udp, Protocol: UDP, Reach: ReachHome}, {Name: "Console", Port: port, Host: tcp, Reach: ReachHome}}
	h.Set(loopback, ways)
	if got, err := shout(t, port, strings.Repeat("x", 1<<20)); err != nil || len(got) != 1<<20+3 || !strings.HasSuffix(got, "bye") {
		t.Fatal(len(got), err)
	}
	if got, err := say(dial(t, port), "hi"); err != nil || got != "re:hi" {
		t.Fatal(got, err)
	}
	if got := h.Listed(); len(got) != 2 || !strings.Contains(got[0], "/tcp → ") || !strings.Contains(got[1], "/udp → ") {
		t.Fatal(got)
	}
	// Closing ends what is going on.
	c, err := net.Dial("tcp4", (&net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: port}).String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	_, _ = c.Write([]byte("x"))
	buf := make([]byte, 9)
	if n, _ := c.Read(buf); n != 1 {
		t.Fatal("no answer")
	}
	h.Set(loopback, ways[:1])
	_ = c.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, err := c.Read(buf); err == nil || strings.Contains(err.Error(), "timeout") {
		t.Fatal("the connection outlived the port:", err)
	}
	if _, err := shout(t, port, "x"); err == nil {
		t.Fatal("the port is still open")
	}
}

func TestHomeLimitsClients(t *testing.T) {
	port := freeTCP(t)
	h := newTestHome(t, "", ReachPublic)
	h.Set(loopback, []Access{{Port: port, Host: tcpServer(t), Reach: ReachPublic}})
	open := 0
	buf := make([]byte, 1)
	for range tcpPerClient + 10 {
		c, err := net.Dial("tcp4", (&net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: port}).String())
		if err != nil {
			continue
		}
		defer c.Close()
		_ = c.SetDeadline(time.Now().Add(2 * time.Second))
		_, _ = c.Write([]byte("x"))
		if n, _ := c.Read(buf); n == 1 {
			open++
		}
	}
	if open != tcpPerClient {
		t.Fatal(open, "connections of one client")
	}
}

func TestHomeKnowsItsNeighbours(t *testing.T) {
	h := NewHome("", ReachPublic, func(context.Context) []netip.Prefix {
		return []netip.Prefix{netip.MustParsePrefix("192.168.1.20/24"), netip.MustParsePrefix("203.0.113.9/24"), netip.MustParsePrefix("100.100.1.2/32"),
			netip.MustParsePrefix("169.254.3.4/16"), netip.MustParsePrefix("fd00::5/64")}
	}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	addrs, _ := h.Addresses(context.Background())
	own, public := netip.MustParseAddr("192.168.1.20"), netip.MustParseAddr("203.0.113.9")
	if len(addrs) != 2 || addrs[0] != own || addrs[1] != public {
		t.Fatal(addrs)
	}
	home, everybody := Access{Reach: ReachHome}, Access{Reach: ReachPublic}
	if got := h.pick(home, addrs); len(got) != 1 || got[0] != own {
		t.Fatal("a port for the home network would be open on a public address:", got)
	}
	if got := h.pick(everybody, addrs); len(got) != 2 {
		t.Fatal(got)
	}
	for client, ok := range map[string]bool{"192.168.1.77": true, "192.168.2.77": false, "8.8.8.8": false, "100.64.0.9": false, "::ffff:192.168.1.3": false} {
		if got := h.admit(home, own, netip.MustParseAddr(client)); got != ok {
			t.Errorf("home, %s: %v", client, got)
		}
		if !h.admit(everybody, own, netip.MustParseAddr(client)) {
			t.Errorf("public, %s was refused", client)
		}
	}
	if h.admit(home, public, netip.MustParseAddr("203.0.113.10")) {
		t.Error("a neighbour on a public network is no home network")
	}
}

func TestReachNeedsTheOwner(t *testing.T) {
	for _, c := range []struct {
		owner, asked string
		ok           bool
	}{{"", "", true}, {"", ReachHome, false}, {ReachHome, ReachHome, true}, {ReachHome, ReachPublic, false}, {ReachPublic, ReachHome, true}, {ReachPublic, ReachPublic, true}, {ReachPublic, "world", false}} {
		if ReachAllowed(c.owner, c.asked) != c.ok {
			t.Errorf("%+v", c)
		}
	}
	// What was open before the owner took the permission back stays closed after a restart.
	path := filepath.Join(t.TempDir(), "home.json")
	tcp, port := tcpServer(t), freeTCP(t)
	first := newTestHome(t, path, ReachPublic)
	first.Set(loopback, []Access{{Name: "a", Port: port, Host: tcp, Reach: ReachPublic}})
	if _, err := shout(t, port, "x"); err != nil {
		t.Fatal(err)
	}
	first.Relay.mu.Lock()
	first.path = ""
	first.Relay.mu.Unlock()
	first.Set(nil, nil)
	for _, allowed := range []string{ReachHome, ReachPublic} {
		again := newTestHome(t, path, allowed)
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() {
			again.Keep(ctx, func(context.Context) ([]netip.Addr, error) { return loopback, nil })
			close(done)
		}()
		time.Sleep(150 * time.Millisecond)
		if _, err := shout(t, port, "x"); (err == nil) != (allowed == ReachPublic) {
			t.Errorf("allowed %s: %v", allowed, err)
		}
		cancel()
		<-done
	}
}

func TestSyncBeyondTheTailnet(t *testing.T) {
	tcp, port := tcpServer(t), freeTCP(t)
	status := `{"BackendState":"Running","Self":{"DNSName":"server.example.ts.net.","CapMap":{"funnel":null}}}`
	serve := `{"TCP":{"10000":{"HTTPS":true}},"Web":{"server.example.ts.net:10000":{"Handlers":{"/":{"Proxy":"http://127.0.0.1:21007"}}}},"AllowFunnel":{"server.example.ts.net:10000":true}}`
	m := &machine{answer: func(line string) (string, error) {
		switch line {
		case "tailscale status --json":
			return status, nil
		case "tailscale serve status --json":
			return serve, nil
		}
		return "", nil
	}}
	h := newTestHome(t, "", ReachPublic)
	net := Tailnet{Run: m.run, Home: h}
	ways := []Access{{Name: "Game", Port: port, Host: tcp, Reach: ReachHome}, {Name: "Page", Port: 8443, Host: 21001, Web: true, Reach: ReachPublic},
		{Name: "Private again", Port: 10000, Host: 21007, Web: true}, {Name: "Wrong port", Port: 9000, Host: 21002, Web: true, Reach: ReachPublic}, {Name: "Private", Port: 9001, Host: 21003}}
	out, err := net.Sync(context.Background(), ways)
	if err != nil || len(out.Ports) != 5 || len(out.Home) != 0 { // the test's "home" is loopback, which is never announced
		t.Fatalf("%+v %v", out, err)
	}
	by := map[int]PortResult{}
	for _, p := range out.Ports {
		by[p.Port] = p
	}
	if by[8443].Outside != "" || by[8443].Reach != ReachPublic || by[9000].Outside == "" || by[9000].Error != "" || by[9001].Reach != "" || by[10000].Reach != "" {
		t.Fatalf("%+v", by)
	}
	for _, want := range []string{"tailscale funnel --bg --https=8443 http://127.0.0.1:21001", "tailscale serve --https=10000 off", "tailscale serve --bg --https=10000 http://127.0.0.1:21007",
		"tailscale serve --bg --https=9000 http://127.0.0.1:21002", "tailscale serve --bg --tcp=9001 tcp://127.0.0.1:21003"} {
		if !m.called(want) {
			t.Errorf("%q was not called: %v", want, m.calls)
		}
	}

	// Without the right in the tailnet, or without the owner, it stays private.
	status = `{"BackendState":"Running","Self":{"DNSName":"server.example.ts.net."}}`
	serve = "{}"
	for _, allowed := range []string{ReachPublic, ReachHome} {
		m.forget()
		h.Allowed = allowed
		out, err = net.Sync(context.Background(), ways[1:2])
		if err != nil || out.Ports[0].Outside == "" || out.Ports[0].Error != "" || m.called("funnel") || !m.called("serve --bg --https=8443") {
			t.Fatalf("%s: %+v %v %v", allowed, out, err, m.calls)
		}
	}
	// An agent without the second relay opens nothing more either.
	out, err = Tailnet{Run: m.run}.Sync(context.Background(), ways[:1])
	if err != nil || out.Ports[0].Outside == "" {
		t.Fatalf("%+v %v", out, err)
	}
}

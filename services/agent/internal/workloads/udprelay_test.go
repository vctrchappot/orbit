package workloads

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/netip"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// udpServer answers like a workload would and says which client it saw.
func udpServer(t *testing.T) (port int, seen chan string) {
	t.Helper()
	seen = make(chan string, 1000)
	for port = PortMin; port <= PortMax; port++ {
		conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: port})
		if err != nil {
			continue
		}
		t.Cleanup(func() { _ = conn.Close() })
		go func() {
			buf := make([]byte, udpPacket)
			for {
				n, from, err := conn.ReadFromUDP(buf)
				if err != nil {
					return
				}
				seen <- from.String()
				_, _ = conn.WriteToUDP(append([]byte("re:"), buf[:n]...), from)
			}
		}()
		return port, seen
	}
	t.Fatal("no free port")
	return 0, nil
}

func freeUDP(t *testing.T) int {
	t.Helper()
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	return conn.LocalAddr().(*net.UDPAddr).Port
}

var loopback = []netip.Addr{netip.MustParseAddr("127.0.0.1")}

func newTestRelay(t *testing.T, path string) *Relay {
	r := NewRelay(path, slog.New(slog.NewTextHandler(io.Discard, nil)))
	r.find = func(netip.Addr) (string, int, error) { return "lo", 1, nil }
	r.listen = func(_ string, at netip.AddrPort) (*net.UDPConn, error) {
		return net.ListenUDP("udp", net.UDPAddrFromAddrPort(at))
	}
	t.Cleanup(func() { r.Set(nil, nil) })
	return r
}

func dial(t *testing.T, port int) *net.UDPConn {
	t.Helper()
	c, err := net.DialUDP("udp4", nil, &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: port})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c
}

func say(c *net.UDPConn, text string) (string, error) {
	if _, err := c.Write([]byte(text)); err != nil {
		return "", err
	}
	_ = c.SetReadDeadline(time.Now().Add(2 * time.Second))
	buf := make([]byte, udpPacket)
	n, err := c.Read(buf)
	return string(buf[:n]), err
}

func TestRelayKeepsClientsApart(t *testing.T) {
	host, seen := udpServer(t)
	port := freeUDP(t)
	r := newTestRelay(t, "")
	if res := r.Set(loopback, []Access{{Name: "Game", Port: port, Host: host, Protocol: UDP}}); res[0].Error != "" || res[0].Protocol != UDP {
		t.Fatalf("%+v", res)
	}
	a, b := dial(t, port), dial(t, port)
	big := strings.Repeat("x", 8000) // more than one packet of any network
	for _, c := range []struct {
		conn *net.UDPConn
		text string
	}{{a, "one"}, {b, "two"}, {a, big}, {b, ""}} {
		if got, err := say(c.conn, c.text); err != nil || got != "re:"+c.text {
			t.Fatalf("%d bytes back: %v", len(got), err)
		}
	}
	first, second, third := <-seen, <-seen, <-seen
	if first == second || first != third {
		t.Fatal("the workload cannot tell its clients apart:", first, second, third)
	}
	if got := r.Listed(); len(got) != 1 || !strings.Contains(got[0], "/udp → 127.0.0.1:") {
		t.Fatal(got)
	}
	// The same list again must not end conversations.
	r.Set(loopback, []Access{{Name: "Game", Port: port, Host: host, Protocol: UDP}})
	if _, err := say(a, "x"); err != nil {
		t.Fatal(err)
	}
	<-seen // the empty one
	if again := <-seen; again != first {
		t.Fatal("the conversation was cut:", again, first)
	}
	r.Set(loopback, nil)
	if _, err := say(a, "x"); err == nil {
		t.Fatal("a closed port still answers")
	}
	if conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: port}); err != nil {
		t.Fatal("the port was not given back:", err)
	} else {
		conn.Close()
	}
}

func TestRelayRefuses(t *testing.T) {
	host, _ := udpServer(t)
	r := newTestRelay(t, "")
	busy, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer busy.Close()
	for _, w := range []Access{
		{Port: 9000, Host: 8080, Protocol: UDP}, // a service of the device
		{Port: 53, Host: host, Protocol: UDP},
		{Port: 9000, Host: host, Protocol: UDP, Web: true},
		{Port: busy.LocalAddr().(*net.UDPAddr).Port, Host: host, Protocol: UDP},
	} {
		if res := r.Set(loopback, []Access{w}); res[0].Error == "" {
			t.Errorf("%+v was opened", w)
		}
	}
	if res := r.Set(nil, []Access{{Port: freeUDP(t), Host: host, Protocol: UDP}}); res[0].Error == "" {
		t.Error("opened without an address of the tailnet")
	}
	if _, _, err := interfaceOf(netip.MustParseAddr("100.99.98.97")); err == nil {
		t.Error("found an interface for an address that is not here")
	}
}

func TestRelayLimitsConversations(t *testing.T) {
	host, _ := udpServer(t)
	port := freeUDP(t)
	r := newTestRelay(t, "")
	r.idle = 300 * time.Millisecond
	r.Set(loopback, []Access{{Port: port, Host: host, Protocol: UDP}})
	answered := 0
	for range udpPerClient {
		if _, err := say(dial(t, port), "x"); err == nil {
			answered++
		}
	}
	more := dial(t, port)
	_, _ = more.Write([]byte("x"))
	_ = more.SetReadDeadline(time.Now().Add(50 * time.Millisecond))
	if _, err := more.Read(make([]byte, 9)); err == nil && r.total.Load() > udpPerClient {
		t.Fatal("one client can take everything")
	}
	if answered != udpPerClient {
		t.Fatal("answered", answered)
	}
	for range 200 { // silent clients make room
		if r.total.Load() == 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if got, err := say(more, "y"); err != nil || got != "re:y" {
		t.Fatal(got, err, r.total.Load())
	}
}

func TestRelayComesBack(t *testing.T) {
	host, _ := udpServer(t)
	port := freeUDP(t)
	path := filepath.Join(t.TempDir(), "udp.json")
	first := newTestRelay(t, path)
	first.Set(loopback, []Access{{Name: "Game", Port: port, Host: host, Protocol: UDP}})
	// The program ends without closing anything in the list.
	first.mu.Lock()
	for _, d := range first.open {
		d.close()
	}
	first.path = ""
	first.mu.Unlock()

	again := newTestRelay(t, path)
	asked := 0
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		again.Keep(ctx, func(context.Context) ([]netip.Addr, error) { asked++; return loopback, nil })
		close(done)
	}()
	c := dial(t, port)
	var err error
	for range 50 {
		if _, err = say(c, "x"); err == nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err != nil {
		t.Fatal("not open again without the control plane:", err)
	}
	if !again.settled() {
		t.Fatal("it would ask Tailscale all the time")
	}
	again.mu.Lock()
	again.find = func(netip.Addr) (string, int, error) { return "lo", 2, nil }
	again.mu.Unlock()
	if again.settled() {
		t.Fatal("did not notice Tailscale's new interface")
	}
	again.mu.Lock()
	again.find = func(netip.Addr) (string, int, error) { return "", 0, errors.New("gone") }
	again.mu.Unlock()
	if again.settled() {
		t.Fatal("did not notice that Tailscale is gone")
	}
	cancel()
	<-done
	if asked != 1 {
		t.Error("asked", asked, "times")
	}
}

func TestSyncSplitsTheProtocols(t *testing.T) {
	host, _ := udpServer(t)
	port := freeUDP(t)
	m := &machine{answer: func(line string) (string, error) {
		if line == "tailscale status --json" {
			return `{"BackendState":"Running","Self":{"DNSName":"server.example.ts.net.","TailscaleIPs":["127.0.0.1"]}}`, nil
		}
		return "{}", nil
	}}
	relay := newTestRelay(t, "")
	both := []Access{{Name: "a", Port: port, Host: host, Protocol: UDP}, {Name: "b", Port: port, Host: PortMax}}
	out, err := Tailnet{Run: m.run, UDP: relay}.Sync(context.Background(), both)
	res := out.Ports
	if err != nil || len(res) != 2 || res[0].Error+res[1].Error != "" || res[0].Protocol == res[1].Protocol {
		t.Fatalf("%+v %v", res, err)
	}
	for _, c := range m.calls {
		if strings.Contains(c, "--bg") && !strings.HasSuffix(c, "tcp://127.0.0.1:21999") {
			t.Fatal("opened UDP as TCP:", c)
		}
	}
	if _, err := say(dial(t, port), "x"); err != nil {
		t.Fatal(err)
	}
}

func TestQuadletForUDP(t *testing.T) {
	w := sample()
	w.Containers[0].Ports = []Port{{Container: 27015, Host: PortMin}, {Container: 27015, Host: PortMin + 1, Protocol: UDP}}
	files, err := Files(w)
	if err != nil {
		t.Fatal(err)
	}
	text := files["orbit-wl_0123456789ab-app-server.container"]
	for _, line := range []string{"PublishPort=127.0.0.1:21000:27015\n", "PublishPort=127.0.0.1:21001:27015/udp\n"} {
		if !strings.Contains(text, line) {
			t.Errorf("%q is missing", line)
		}
	}
	for _, bad := range []string{"sctp", "UDP", "udp\nPodmanArgs=--privileged", "tcp"} {
		w.Containers[0].Ports[1].Protocol = bad
		if w.Validate() == nil {
			t.Errorf("%q was accepted", bad)
		}
	}
}

// A program that asks from a new port every time must not lock itself out, nor
// cut the conversation that it is having.
func TestRelayGivesUpTheQuietest(t *testing.T) {
	host, _ := udpServer(t)
	port := freeUDP(t)
	r := newTestRelay(t, "")
	r.quiet = 0
	r.Set(loopback, []Access{{Port: port, Host: host, Protocol: UDP}})
	playing := dial(t, port)
	for i := range 3 * udpPerClient {
		if _, err := say(dial(t, port), "x"); err != nil {
			t.Fatal(i, err)
		}
		if _, err := say(playing, "still here"); err != nil {
			t.Fatal(i, err)
		}
	}
	if n := len(r.open[Door{port, UDP}].(*udpDoor).talks); n != udpPerClient {
		t.Fatal(n, "conversations")
	}
}

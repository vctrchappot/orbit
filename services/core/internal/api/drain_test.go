package api

import (
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// A client that sends its body apart from the head, wants the connection closed
// and is slow to read must still get the whole answer.
func TestSlowClientGetsTheWholeAnswer(t *testing.T) {
	const size = 32 << 10
	ts := httptest.NewServer(drainBody(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		time.Sleep(50 * time.Millisecond)
		_, _ = io.WriteString(w, strings.Repeat("x", size))
	})))
	defer ts.Close()
	c, err := net.Dial("tcp", ts.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	_, _ = io.WriteString(c, "POST / HTTP/1.1\r\nHost: x\r\nConnection: close\r\nContent-Length: 2\r\n\r\n")
	time.Sleep(10 * time.Millisecond)
	_, _ = io.WriteString(c, "{}")
	time.Sleep(900 * time.Millisecond) // Go closes after half a second
	got, err := io.ReadAll(c)
	if err != nil || strings.Count(string(got), "x") < size {
		t.Errorf("%d bytes, %v", len(got), err)
	}
}

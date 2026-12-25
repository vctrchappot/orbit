package api

import (
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

func TestRefusedUploadStillGetsItsAnswer(t *testing.T) {
	b := newWorkloadBench(t)
	base, _ := url.Parse(b.ts.URL)
	// The device allows no files, so the upload is refused before it is read.
	req, err := http.NewRequest("PUT", b.ts.URL+"/api/v1/devices/"+b.device.deviceID+"/files/stream?root=home&path=x", strings.NewReader(strings.Repeat("x", 100<<10)))
	if err != nil {
		t.Fatal(err)
	}
	req.Close = true
	req.Header.Set("Origin", b.ts.URL)
	for _, c := range b.client.Jar.Cookies(base) {
		req.AddCookie(c)
	}
	conn, err := net.Dial("tcp", base.Host)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if err := req.Write(conn); err != nil {
		t.Fatal(err)
	}
	answer, err := io.ReadAll(conn)
	if err != nil || !strings.HasPrefix(string(answer), "HTTP/1.1 4") || strings.HasPrefix(string(answer), "HTTP/1.1 401") {
		t.Fatalf("%v: %.200s", err, answer)
	}
	if !strings.Contains(string(answer), "file-roots") {
		t.Errorf("not the answer about files: %.400s", answer)
	}
}

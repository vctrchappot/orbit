package main

import "testing"

func TestTokensTravelEncrypted(t *testing.T) {
	for in, ok := range map[string]bool{
		"https://box.example.ts.net": true, "http://127.0.0.1:8080": true, "http://localhost:3000": true,
		"http://[::1]:8080": true, "http://100.64.0.5:8080": true, "http://box.example.ts.net": true,
		"http://192.168.1.2": false, "http://box": false, "http://example.com": false, "http://ts.net.example.com": false,
		"box": false, "ftp://127.0.0.1": false, "": false,
	} {
		if err := safeServer(in); (err == nil) != ok {
			t.Errorf("%s: %v", in, err)
		}
	}
}

func TestWindowsArgumentsStayWhole(t *testing.T) {
	for in, want := range map[string]string{
		`BOX\Ann Lee`:         `"BOX\Ann Lee"`,
		`a" --allow-weaken "`: `"a\" --allow-weaken \""`,
		`ends with \`:         `"ends with \\"`,
		`a\"b`:                `"a\\\"b"`,
		``:                    `""`,
	} {
		if got := windowsArg(in); got != want {
			t.Errorf("%s: got %s, want %s", in, got, want)
		}
	}
}

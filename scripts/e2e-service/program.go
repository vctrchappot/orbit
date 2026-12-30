// A tiny game server for the end-to-end test of the Service API: TCP and UDP on
// one port, a number that it keeps in /data, and a secret that it never shows.
package main

import (
	"crypto/sha256"
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

var version = "dev" // set by the linker; "broken" ends at once

const (
	address = ":27015"
	file    = "/data/number"
)

var mu sync.Mutex

func answer(question string) string {
	mu.Lock()
	defer mu.Unlock()
	raw, _ := os.ReadFile(file)
	n, _ := strconv.Atoi(string(raw))
	if strings.TrimSpace(question) == "add" {
		n++
		if err := os.WriteFile(file, []byte(strconv.Itoa(n)), 0o600); err != nil {
			return "error " + err.Error()
		}
	}
	return fmt.Sprintf("version=%s number=%d title=%s secret=%x", version, n, os.Getenv("TITLE"), sha256.Sum256([]byte(os.Getenv("PASSWORD"))))
}

func main() {
	if len(os.Args) > 1 && os.Args[1] == "check" {
		c, err := net.DialTimeout("tcp", "127.0.0.1"+address, 2*time.Second)
		if err != nil {
			os.Exit(1)
		}
		_ = c.Close()
		return
	}
	if version == "broken" {
		_ = os.WriteFile(file, []byte("666"), 0o600) // spoils the data as well
		fmt.Println("this version does not work")
		os.Exit(1)
	}
	udp, err := net.ListenPacket("udp", address)
	if err != nil {
		panic(err)
	}
	tcp, err := net.Listen("tcp", address)
	if err != nil {
		panic(err)
	}
	fmt.Println("ready, version", version)
	go func() {
		buf := make([]byte, 1500)
		for {
			n, from, err := udp.ReadFrom(buf)
			if err == nil {
				_, _ = udp.WriteTo([]byte(answer(string(buf[:n]))), from)
			}
		}
	}()
	for {
		c, err := tcp.Accept()
		if err != nil {
			continue
		}
		go func() {
			defer c.Close()
			buf := make([]byte, 100)
			n, _ := c.Read(buf)
			_, _ = c.Write([]byte(answer(string(buf[:n]))))
		}()
	}
}

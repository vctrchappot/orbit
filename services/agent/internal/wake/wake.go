// Package wake sends a Wake-on-LAN packet for a neighbour when the control
// plane is not on the same network segment.
package wake

import (
	"bytes"
	"errors"
	"fmt"
	"net"
)

type Request struct {
	MAC        string   `json:"mac"`
	Broadcasts []string `json:"broadcasts"`
	Port       int      `json:"port"`
}

func magicPacket(mac net.HardwareAddr) []byte {
	return append(bytes.Repeat([]byte{0xff}, 6), bytes.Repeat(mac, 16)...)
}

// allowed limits targets to broadcast addresses on local networks, so the relay
// cannot be used to send traffic to arbitrary hosts.
func allowed(ip net.IP) bool {
	v4 := ip.To4()
	return v4 != nil && (v4.Equal(net.IPv4bcast) || (v4.IsPrivate() && v4[3] == 255))
}

// Send broadcasts the packet three times to every allowed target.
func Send(req Request) error {
	mac, err := net.ParseMAC(req.MAC)
	if err != nil || len(mac) != 6 {
		return fmt.Errorf("invalid MAC %q", req.MAC)
	}
	if req.Port < 1 || req.Port > 65535 {
		req.Port = 9
	}
	sent := 0
	var last error = errors.New("no local broadcast target")
	for i, target := range req.Broadcasts {
		ip := net.ParseIP(target)
		if i >= 8 || !allowed(ip) {
			continue
		}
		conn, err := net.DialUDP("udp4", nil, &net.UDPAddr{IP: ip, Port: req.Port})
		if err != nil {
			last = err
			continue
		}
		for range 3 {
			if _, err := conn.Write(magicPacket(mac)); err != nil {
				last = err
			} else {
				sent++
			}
		}
		_ = conn.Close()
	}
	if sent == 0 {
		return last
	}
	return nil
}

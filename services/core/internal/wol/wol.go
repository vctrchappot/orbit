package wol

import (
	"fmt"
	"net"
	"strings"
)

const PacketSize = 102

// ParseMAC strictly parses a 6-byte Ethernet MAC address (colon, hyphen, or plain hex).
func ParseMAC(raw string) (net.HardwareAddr, string, error) {
	cleaned := strings.TrimSpace(strings.ToUpper(raw))
	if cleaned == "" {
		return nil, "", fmt.Errorf("MAC address is empty")
	}
	// Support plain 12 hex digits too
	if len(cleaned) == 12 && !strings.ContainsAny(cleaned, ":-.") {
		var parts []string
		for i := 0; i < 12; i += 2 {
			parts = append(parts, cleaned[i:i+2])
		}
		cleaned = strings.Join(parts, ":")
	}
	hw, err := net.ParseMAC(cleaned)
	if err != nil {
		return nil, "", fmt.Errorf("invalid MAC address %q: %w", raw, err)
	}
	if len(hw) != 6 {
		return nil, "", fmt.Errorf("MAC address must be 6 bytes (EUI-48), got %d", len(hw))
	}
	return hw, strings.ToUpper(hw.String()), nil
}

// BuildMagicPacket constructs an IEEE 802.3 magic packet: 6x 0xFF followed by 16 repetitions of the 6-byte MAC.
func BuildMagicPacket(hw net.HardwareAddr) ([]byte, error) {
	if len(hw) != 6 {
		return nil, fmt.Errorf("MAC address must be 6 bytes, got %d", len(hw))
	}
	pkt := make([]byte, PacketSize)
	for i := 0; i < 6; i++ {
		pkt[i] = 0xFF
	}
	for i := 0; i < 16; i++ {
		copy(pkt[6+i*6:], hw)
	}
	return pkt, nil
}

// Sender sends Wake-on-LAN UDP magic packets.
type Sender interface {
	Send(macAddress, broadcastAddr string, port int) (normalizedMAC string, err error)
}

type UDPSender struct{}

func (UDPSender) Send(macAddress, broadcastAddr string, port int) (string, error) {
	hw, normalized, err := ParseMAC(macAddress)
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(broadcastAddr) == "" {
		broadcastAddr = "255.255.255.255"
	}
	if port < 1 || port > 65535 {
		port = 9
	}
	packet, err := BuildMagicPacket(hw)
	if err != nil {
		return normalized, err
	}

	ip := net.ParseIP(broadcastAddr)
	if ip == nil {
		ips, lookupErr := net.LookupIP(broadcastAddr)
		if lookupErr != nil || len(ips) == 0 {
			return normalized, fmt.Errorf("invalid broadcast address %q", broadcastAddr)
		}
		ip = ips[0]
	}

	addr := &net.UDPAddr{IP: ip, Port: port}
	conn, err := net.DialUDP("udp4", nil, addr)
	if err != nil {
		return normalized, fmt.Errorf("dial UDP %s: %w", addr.String(), err)
	}
	defer conn.Close()

	n, err := conn.Write(packet)
	if err != nil {
		return normalized, fmt.Errorf("send magic packet to %s: %w", addr.String(), err)
	}
	if n != PacketSize {
		return normalized, fmt.Errorf("short magic packet write: %d of %d bytes", n, PacketSize)
	}
	return normalized, nil
}

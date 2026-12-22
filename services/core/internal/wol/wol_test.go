package wol

import (
	"bytes"
	"net"
	"testing"
	"time"
)

func TestParseMACAndBuildPacket(t *testing.T) {
	cases := []struct {
		input   string
		want    string
		wantErr bool
	}{
		{"aa:bb:cc:dd:ee:ff", "AA:BB:CC:DD:EE:FF", false},
		{"AA-BB-CC-DD-EE-FF", "AA:BB:CC:DD:EE:FF", false},
		{"aabbccddeeff", "AA:BB:CC:DD:EE:FF", false},
		{"", "", true},
		{"not-a-mac", "", true},
		{"aa:bb:cc:dd:ee:ff:11:22", "", true},
	}

	for _, tc := range cases {
		hw, norm, err := ParseMAC(tc.input)
		if (err != nil) != tc.wantErr {
			t.Fatalf("ParseMAC(%q) err=%v, wantErr=%v", tc.input, err, tc.wantErr)
		}
		if err != nil {
			continue
		}
		if norm != tc.want {
			t.Fatalf("ParseMAC(%q) norm=%q, want %q", tc.input, norm, tc.want)
		}
		pkt, err := BuildMagicPacket(hw)
		if err != nil {
			t.Fatalf("BuildMagicPacket failed: %v", err)
		}
		if len(pkt) != PacketSize {
			t.Fatalf("packet len=%d, want %d", len(pkt), PacketSize)
		}
		if !bytes.Equal(pkt[:6], []byte{0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF}) {
			t.Fatal("missing 6-byte 0xFF sync header")
		}
		for i := 0; i < 16; i++ {
			chunk := pkt[6+i*6 : 6+(i+1)*6]
			if !bytes.Equal(chunk, hw) {
				t.Fatalf("repetition %d mismatch", i)
			}
		}
	}
}

func TestUDPSenderLoopback(t *testing.T) {
	pc, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen udp: %v", err)
	}
	defer pc.Close()
	_ = pc.SetDeadline(time.Now().Add(2 * time.Second))

	port := pc.LocalAddr().(*net.UDPAddr).Port
	norm, err := (UDPSender{}).Send("11:22:33:44:55:66", "127.0.0.1", port)
	if err != nil {
		t.Fatalf("Send failed: %v", err)
	}
	if norm != "11:22:33:44:55:66" {
		t.Fatalf("unexpected norm MAC: %s", norm)
	}

	buf := make([]byte, 256)
	n, _, err := pc.ReadFrom(buf)
	if err != nil {
		t.Fatalf("read udp packet: %v", err)
	}
	if n != PacketSize {
		t.Fatalf("received %d bytes, want %d", n, PacketSize)
	}
}

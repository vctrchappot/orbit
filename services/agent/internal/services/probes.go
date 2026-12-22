package services

import (
	"bufio"
	"context"
	"net"
	"strings"
	"time"
)

// probeSSH reports whether an SSH server answers on loopback port 22 and reads
// its identification banner. Managing sshd needs administrator rights, so this
// adapter is always read-only.
func (p *Prober) probeSSH(ctx context.Context) Service {
	s := Service{ID: "sshd", Name: "SSH server", Endpoint: p.sshAddr,
		ControlNote: "Read-only: enabling or disabling the SSH server needs administrator rights, which the agent never uses."}
	if banner, ok := readBanner(ctx, p.sshAddr, 1500*time.Millisecond); ok {
		s.Status = StatusRunning
		s.Version = SSHVersion(banner)
		return s
	}
	if sshInstalled() {
		s.Status = StatusStopped
		s.Detail = sshStoppedHint
		return s
	}
	s.Status = StatusNotInstalled
	return s
}

// SSHVersion extracts the software version from an RFC 4253 banner such as
// "SSH-2.0-OpenSSH_9.8" (→ "OpenSSH_9.8").
func SSHVersion(banner string) string {
	banner = strings.TrimSpace(banner)
	if !strings.HasPrefix(banner, "SSH-") {
		return ""
	}
	parts := strings.SplitN(banner, "-", 3)
	if len(parts) < 3 {
		return ""
	}
	return strings.Fields(parts[2] + " ")[0]
}

func readBanner(ctx context.Context, addr string, timeout time.Duration) (string, bool) {
	d := net.Dialer{Timeout: timeout}
	c, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return "", false
	}
	defer c.Close()
	_ = c.SetReadDeadline(time.Now().Add(timeout))
	line, err := bufio.NewReader(c).ReadString('\n')
	if err != nil && line == "" {
		// Port is open but nothing identified itself: still listening.
		return "", true
	}
	return line, true
}

// probeSunshine checks the Sunshine game-streaming host's local web UI port.
func (p *Prober) probeSunshine(ctx context.Context) Service {
	s := Service{ID: "sunshine", Name: "Sunshine", Endpoint: p.sunshineAddr,
		ControlNote: "Read-only: Sunshine runs as a system service on most installs. Pair Moonlight clients from Sunshine's own web UI."}
	if tcpOpen(ctx, p.sunshineAddr, time.Second) {
		s.Status = StatusRunning
		s.Detail = "Web UI on https://localhost:47990"
		return s
	}
	if sunshineInstalled() {
		s.Status = StatusStopped
		s.Detail = "Installed but the web UI isn't listening"
		return s
	}
	s.Status = StatusNotInstalled
	return s
}

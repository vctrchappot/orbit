package sessions

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/vctr/compute-hub/services/core/internal/model"
	"golang.org/x/crypto/ssh"
)

var (
	ErrHostNotAllowed = errors.New("target host must be a private LAN, Tailscale (100.64.0.0/10), or loopback IP")
	ErrSessionClosed  = errors.New("session is not active")
)

// ValidatePrivateHost enforces that SSH targets stay on Tailscale (CGNAT 100.64.0.0/10),
// RFC1918 LAN, link-local, or loopback addresses — preventing SSRF to public internet hosts.
func ValidatePrivateHost(host string) (net.IP, error) {
	trimmed := strings.TrimSpace(host)
	if trimmed == "" {
		return nil, ErrHostNotAllowed
	}
	ip := net.ParseIP(trimmed)
	if ip == nil {
		// Allow local/tailnet DNS resolution only if every resolved IP is private/tailnet/loopback.
		ips, err := net.LookupIP(trimmed)
		if err != nil || len(ips) == 0 {
			return nil, fmt.Errorf("%w: could not resolve %q", ErrHostNotAllowed, trimmed)
		}
		for _, candidate := range ips {
			if !isAllowedIP(candidate) {
				return nil, fmt.Errorf("%w: resolved non-private IP %s", ErrHostNotAllowed, candidate.String())
			}
		}
		ip = ips[0]
	}
	if !isAllowedIP(ip) {
		return nil, fmt.Errorf("%w: %s", ErrHostNotAllowed, ip.String())
	}
	return ip, nil
}

func isAllowedIP(ip net.IP) bool {
	if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() {
		return true
	}
	// Tailscale IPv4 CGNAT range: 100.64.0.0/10
	if ip4 := ip.To4(); ip4 != nil {
		if ip4[0] == 100 && ip4[1] >= 64 && ip4[1] <= 127 {
			return true
		}
	}
	// Tailscale IPv6 ULA: fd7a:115c:a1e0::/48 (covered by IsPrivate in Go 1.17+, double-checked here)
	return false
}

// ParseSigner builds an ssh.Signer from either inline PEM key bytes or a fallback 0600 file path.
// Inline keys are kept strictly in memory and never persisted or logged.
func ParseSigner(inlinePEM, passphrase, fallbackKeyPath string) (ssh.Signer, error) {
	var raw []byte
	if strings.TrimSpace(inlinePEM) != "" {
		raw = []byte(inlinePEM)
	} else if strings.TrimSpace(fallbackKeyPath) != "" {
		b, err := os.ReadFile(fallbackKeyPath)
		if err != nil {
			return nil, fmt.Errorf("read configured SSH key: %w", err)
		}
		raw = b
	} else {
		return nil, errors.New("an SSH private key is required (paste a per-session key or configure COMPUTE_HUB_SSH_KEY_PATH)")
	}

	if passphrase != "" {
		signer, err := ssh.ParsePrivateKeyWithPassphrase(raw, []byte(passphrase))
		if err != nil {
			return nil, fmt.Errorf("unlock SSH private key: %w", err)
		}
		return signer, nil
	}
	signer, err := ssh.ParsePrivateKey(raw)
	if err != nil {
		return nil, fmt.Errorf("parse SSH private key: %w", err)
	}
	return signer, nil
}

type OpenConfig struct {
	SessionID  string
	Host       string
	Port       int
	Username   string
	Signer     ssh.Signer
	Cols       int
	Rows       int
	IdleTTL    time.Duration
	MaxTTL     time.Duration
	DialTimout time.Duration
	// CheckHostKey decides whether the device is the one it claims to be.
	CheckHostKey func(fingerprint string) error
}

type LiveSSH struct {
	SessionID   string
	HostKeyFP   string
	client      *ssh.Client
	session     *ssh.Session
	stdin       io.WriteCloser
	stdout      io.Reader
	stderr      io.Reader
	cancel      context.CancelFunc
	mu          sync.Mutex
	closed      bool
	lastActive  time.Time
	terminateFn func(reason string)
}

func (l *LiveSSH) Stdout() io.Reader { return l.stdout }
func (l *LiveSSH) Stderr() io.Reader { return l.stderr }

func (l *LiveSSH) Write(p []byte) (int, error) {
	l.Touch()
	return l.stdin.Write(p)
}

func (l *LiveSSH) Resize(cols, rows int) error {
	if cols < 20 {
		cols = 80
	}
	if rows < 5 {
		rows = 24
	}
	if cols > 400 {
		cols = 400
	}
	if rows > 200 {
		rows = 200
	}
	l.Touch()
	return l.session.WindowChange(rows, cols)
}

func (l *LiveSSH) Touch() {
	l.mu.Lock()
	l.lastActive = time.Now()
	l.mu.Unlock()
}

func (l *LiveSSH) Wait() error {
	return l.session.Wait()
}

func (l *LiveSSH) Close() {
	l.mu.Lock()
	if l.closed {
		l.mu.Unlock()
		return
	}
	l.closed = true
	l.mu.Unlock()
	if l.cancel != nil {
		l.cancel()
	}
	_ = l.stdin.Close()
	_ = l.session.Close()
	_ = l.client.Close()
}

// Broker tracks active interactive SSH sessions so admins can terminate any session immediately
// and idle/max-duration limits are enforced reliably.
type Broker struct {
	mu     sync.RWMutex
	active map[string]*LiveSSH
}

func NewBroker() *Broker {
	return &Broker{active: make(map[string]*LiveSSH)}
}

func (b *Broker) OpenSSH(ctx context.Context, cfg OpenConfig) (*LiveSSH, error) {
	ip, err := ValidatePrivateHost(cfg.Host)
	if err != nil {
		return nil, err
	}
	if cfg.Port < 1 || cfg.Port > 65535 {
		cfg.Port = 22
	}
	if strings.TrimSpace(cfg.Username) == "" {
		return nil, errors.New("ssh_username is required")
	}
	if cfg.Signer == nil {
		return nil, errors.New("ssh signer is required")
	}
	if cfg.CheckHostKey == nil {
		return nil, errors.New("a host key check is required")
	}
	if cfg.Cols <= 0 {
		cfg.Cols = 100
	}
	if cfg.Rows <= 0 {
		cfg.Rows = 30
	}
	if cfg.IdleTTL <= 0 {
		cfg.IdleTTL = 15 * time.Minute
	}
	if cfg.MaxTTL <= 0 {
		cfg.MaxTTL = 60 * time.Minute
	}
	if cfg.DialTimout <= 0 {
		cfg.DialTimout = 10 * time.Second
	}

	var hostFP string
	sshCfg := &ssh.ClientConfig{
		User: cfg.Username,
		Auth: []ssh.AuthMethod{ssh.PublicKeys(cfg.Signer)},
		HostKeyCallback: func(_ string, _ net.Addr, key ssh.PublicKey) error {
			sum := sha256.Sum256(key.Marshal())
			hostFP = "SHA256:" + base64.RawStdEncoding.EncodeToString(sum[:])
			return cfg.CheckHostKey(hostFP)
		},
		// A fixed order, so that a device with several keys always shows the same one.
		HostKeyAlgorithms: []string{ssh.KeyAlgoED25519, ssh.KeyAlgoECDSA256, ssh.KeyAlgoECDSA384, ssh.KeyAlgoECDSA521, ssh.KeyAlgoRSASHA512, ssh.KeyAlgoRSASHA256},
		Timeout:           cfg.DialTimout,
	}

	addr := net.JoinHostPort(ip.String(), fmt.Sprintf("%d", cfg.Port))
	dialer := &net.Dialer{Timeout: cfg.DialTimout}
	rawConn, err := dialer.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("connect to SSH %s: %w", addr, err)
	}
	c, chans, reqs, err := ssh.NewClientConn(rawConn, addr, sshCfg)
	if err != nil {
		_ = rawConn.Close()
		return nil, fmt.Errorf("SSH handshake failed: %w", err)
	}
	client := ssh.NewClient(c, chans, reqs)

	sess, err := client.NewSession()
	if err != nil {
		_ = client.Close()
		return nil, fmt.Errorf("open SSH session: %w", err)
	}

	modes := ssh.TerminalModes{
		ssh.ECHO:          1,
		ssh.TTY_OP_ISPEED: 14400,
		ssh.TTY_OP_OSPEED: 14400,
	}
	if err := sess.RequestPty("xterm-256color", cfg.Rows, cfg.Cols, modes); err != nil {
		_ = sess.Close()
		_ = client.Close()
		return nil, fmt.Errorf("request PTY: %w", err)
	}

	stdin, err := sess.StdinPipe()
	if err != nil {
		_ = sess.Close()
		_ = client.Close()
		return nil, err
	}
	stdout, err := sess.StdoutPipe()
	if err != nil {
		_ = sess.Close()
		_ = client.Close()
		return nil, err
	}
	stderr, err := sess.StderrPipe()
	if err != nil {
		_ = sess.Close()
		_ = client.Close()
		return nil, err
	}
	if err := sess.Shell(); err != nil {
		_ = sess.Close()
		_ = client.Close()
		return nil, fmt.Errorf("start remote shell: %w", err)
	}

	watchCtx, cancel := context.WithCancel(context.Background())
	live := &LiveSSH{
		SessionID:  cfg.SessionID,
		HostKeyFP:  hostFP,
		client:     client,
		session:    sess,
		stdin:      stdin,
		stdout:     stdout,
		stderr:     stderr,
		cancel:     cancel,
		lastActive: time.Now(),
	}

	b.mu.Lock()
	b.active[cfg.SessionID] = live
	b.mu.Unlock()

	// Enforce idle timeout and max session duration.
	go func() {
		maxTimer := time.NewTimer(cfg.MaxTTL)
		idleTicker := time.NewTicker(15 * time.Second)
		defer maxTimer.Stop()
		defer idleTicker.Stop()
		for {
			select {
			case <-watchCtx.Done():
				return
			case <-maxTimer.C:
				live.Close()
				return
			case <-idleTicker.C:
				live.mu.Lock()
				idle := time.Since(live.lastActive)
				live.mu.Unlock()
				if idle >= cfg.IdleTTL {
					live.Close()
					return
				}
			}
		}
	}()

	return live, nil
}

func (b *Broker) Unregister(sessionID string) {
	b.mu.Lock()
	delete(b.active, sessionID)
	b.mu.Unlock()
}

func (b *Broker) Terminate(sessionID string) bool {
	b.mu.Lock()
	live := b.active[sessionID]
	delete(b.active, sessionID)
	b.mu.Unlock()
	if live == nil {
		return false
	}
	live.Close()
	return true
}

func (b *Broker) ActiveCount() int {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return len(b.active)
}

// RemoteDesktopLauncher describes an honest deep link / profile for a device.
type RemoteDesktopLauncher struct {
	Kind       string `json:"kind"` // "ssh" | "vnc" | "rdp" | "moonlight"
	Label      string `json:"label"`
	Available  bool   `json:"available"`
	StatusNote string `json:"status_note"`
	URI        string `json:"uri,omitempty"`
	Command    string `json:"command,omitempty"`
	RDPProfile string `json:"rdp_profile,omitempty"`
}

// BuildRemoteDesktopLaunchers returns honest native launchers based on the device's
// real Tailscale/LAN IP, OS, and v0.3 service probe status.
func BuildRemoteDesktopLaunchers(dev model.Device) []RemoteDesktopLauncher {
	host, hostSource := dev.TailnetAddress(), "Tailscale"
	if host == "" {
		host, hostSource = dev.LANAddress(), "LAN"
	}

	sshStatus := serviceStatus(dev, "ssh")
	sunshineStatus := serviceStatus(dev, "sunshine")

	var out []RemoteDesktopLauncher

	// Native SSH
	sshLauncher := RemoteDesktopLauncher{
		Kind:  "ssh",
		Label: "Native SSH",
	}
	if host == "" {
		sshLauncher.StatusNote = "No Tailscale or LAN IP recorded for this device."
	} else {
		sshLauncher.Available = true
		sshLauncher.URI = fmt.Sprintf("ssh://%s", host)
		sshLauncher.Command = fmt.Sprintf("ssh %s", host)
		switch sshStatus {
		case "running":
			sshLauncher.StatusNote = fmt.Sprintf("SSH server detected running · connects via %s (%s).", hostSource, host)
		case "stopped":
			sshLauncher.StatusNote = fmt.Sprintf("SSH server reported stopped on this host. Enable Remote Login / OpenSSH first (%s).", host)
		default:
			sshLauncher.StatusNote = fmt.Sprintf("Connects via %s (%s). SSH daemon status not yet probed.", hostSource, host)
		}
	}
	out = append(out, sshLauncher)

	// OS-specific remote desktop
	switch strings.ToLower(dev.OS) {
	case "darwin":
		l := RemoteDesktopLauncher{
			Kind:  "vnc",
			Label: "macOS Screen Sharing (VNC)",
		}
		if host == "" {
			l.StatusNote = "No Tailscale or LAN IP recorded for this Mac."
		} else {
			l.Available = true
			l.URI = fmt.Sprintf("vnc://%s", host)
			l.Command = fmt.Sprintf("open vnc://%s", host)
			l.StatusNote = fmt.Sprintf("Requires macOS Screen Sharing enabled in System Settings (%s: %s).", hostSource, host)
		}
		out = append(out, l)

	case "windows":
		l := RemoteDesktopLauncher{
			Kind:  "rdp",
			Label: "Windows Remote Desktop (RDP)",
		}
		if host == "" {
			l.StatusNote = "No Tailscale or LAN IP recorded for this Windows machine."
		} else {
			l.Available = true
			l.URI = fmt.Sprintf("rdp://full%%20address=s:%s", host)
			l.RDPProfile = fmt.Sprintf("full address:s:%s\nprompt for credentials:i:1\nauthentication level:i:2\n", host)
			l.StatusNote = fmt.Sprintf("Requires Remote Desktop enabled in Windows Settings (%s: %s).", hostSource, host)
		}
		out = append(out, l)

	default:
		l := RemoteDesktopLauncher{
			Kind:  "vnc",
			Label: "VNC / Remote Desktop",
		}
		if host != "" {
			l.Available = true
			l.URI = fmt.Sprintf("vnc://%s", host)
			l.StatusNote = fmt.Sprintf("Connects to VNC if enabled on %s (%s).", hostSource, host)
		} else {
			l.StatusNote = "No Tailscale or LAN IP recorded for this device."
		}
		out = append(out, l)
	}

	// Moonlight / Sunshine (primarily desktops, or whenever Sunshine was detected)
	if strings.EqualFold(dev.OS, "windows") || sunshineStatus != "" {
		ml := RemoteDesktopLauncher{
			Kind:  "moonlight",
			Label: "Moonlight (Sunshine)",
		}
		if host == "" {
			ml.StatusNote = "No Tailscale or LAN IP recorded for Moonlight pairing."
		} else if sunshineStatus == "running" {
			ml.Available = true
			ml.URI = fmt.Sprintf("moonlight://%s", host)
			ml.StatusNote = fmt.Sprintf("Sunshine detected running · pair in Moonlight client using %s.", host)
		} else if sunshineStatus == "stopped" {
			ml.Available = false
			ml.StatusNote = "Sunshine is installed but currently stopped."
		} else {
			ml.Available = false
			ml.StatusNote = "Sunshine was not detected on this device."
		}
		out = append(out, ml)
	}

	return out
}

func serviceStatus(dev model.Device, id string) string {
	for _, s := range dev.Services {
		if s.ID == id {
			return s.Status
		}
	}
	return ""
}

package client

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/coder/websocket"
	"github.com/vctr/compute-hub/services/agent/internal/actions"
	"github.com/vctr/compute-hub/services/agent/internal/terminal"
)

// streamRequest asks the agent to open a data connection back to the control
// plane for one terminal, TCP forward or file transfer.
type streamRequest struct {
	Kind      string `json:"kind"`
	Cols      int    `json:"cols,omitempty"`
	Rows      int    `json:"rows,omitempty"`
	Port      int    `json:"port,omitempty"`
	RootID    string `json:"root_id,omitempty"`
	Path      string `json:"path,omitempty"`
	Overwrite bool   `json:"overwrite,omitempty"`
}

type streamMessage struct {
	Type    string `json:"type"`
	Message string `json:"message,omitempty"`
	Cols    int    `json:"cols,omitempty"`
	Rows    int    `json:"rows,omitempty"`
	Code    int    `json:"code"`
	Size    int64  `json:"size,omitempty"`
	SHA256  string `json:"sha256,omitempty"`
}

const chunkSize = 64 << 10

func sendMessage(ctx context.Context, conn *websocket.Conn, m streamMessage) error {
	b, err := json.Marshal(m)
	if err != nil {
		return err
	}
	return conn.Write(ctx, websocket.MessageText, b)
}

func (r *Runner) streamURL(id string) (string, error) {
	ws, err := wsEndpoint(r.cfg.ServerURL, "/api/v1/agent/ws")
	if err != nil {
		return "", err
	}
	return strings.TrimSuffix(ws, "/ws") + "/streams/" + id, nil
}

// serveStream handles one stream. Permissions are checked here again: the
// control plane's word is never enough.
func (r *Runner) serveStream(ctx context.Context, id string, req streamRequest) {
	if !validStreamID(id) {
		return
	}
	u, err := r.streamURL(id)
	if err != nil {
		return
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	dialCtx, dialCancel := context.WithTimeout(ctx, 15*time.Second)
	conn, _, err := websocket.Dial(dialCtx, u, &websocket.DialOptions{
		HTTPHeader: http.Header{"Authorization": []string{"Bearer " + r.cfg.AgentToken}},
	})
	dialCancel()
	if err != nil {
		r.logger.Warn("stream dial failed", "kind", req.Kind, "error", err)
		return
	}
	defer conn.CloseNow()
	conn.SetReadLimit(1 << 20)

	switch req.Kind {
	case "terminal":
		err = r.serveTerminal(ctx, cancel, conn, req)
	case "tcp":
		err = r.serveTCP(ctx, cancel, conn, req)
	case "file_get":
		err = r.serveDownload(ctx, conn, req)
	case "file_put":
		err = r.serveUpload(ctx, conn, req)
	default:
		err = errors.New("this agent does not support that stream type")
	}
	if err != nil {
		r.logger.Info("stream ended with error", "kind", req.Kind, "error", err)
		_ = sendMessage(ctx, conn, streamMessage{Type: "error", Message: err.Error()})
	}
	_ = conn.Close(websocket.StatusNormalClosure, "done")
}

func validStreamID(id string) bool {
	if id == "" || len(id) > 80 {
		return false
	}
	for _, c := range id {
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '_') {
			return false
		}
	}
	return true
}

func (r *Runner) serveTerminal(ctx context.Context, cancel context.CancelFunc, conn *websocket.Conn, req streamRequest) error {
	if !r.cfg.AllowTerminal {
		return errors.New("the terminal is disabled on this agent (enable with --allow-terminal)")
	}
	sh, err := terminal.Start(req.Cols, req.Rows)
	if err != nil {
		return err
	}
	defer sh.Close()
	if err := sendMessage(ctx, conn, streamMessage{Type: "ready"}); err != nil {
		return nil
	}
	r.logger.Info("terminal opened")
	defer r.logger.Info("terminal closed")

	exited := make(chan int, 1)
	go func() { exited <- sh.Wait() }()
	output := make(chan struct{})
	go func() {
		defer close(output)
		buf := make([]byte, chunkSize)
		for {
			n, err := sh.Read(buf)
			if n > 0 && conn.Write(ctx, websocket.MessageBinary, buf[:n]) != nil {
				cancel()
				return
			}
			if err != nil {
				return
			}
		}
	}()
	go func() {
		defer cancel()
		for {
			typ, data, err := conn.Read(ctx)
			if err != nil {
				return
			}
			if typ == websocket.MessageBinary {
				if _, err := sh.Write(data); err != nil {
					return
				}
				continue
			}
			var m streamMessage
			if json.Unmarshal(data, &m) == nil && m.Type == "resize" {
				_ = sh.Resize(m.Cols, m.Rows)
			}
		}
	}()
	select {
	case code := <-exited:
		// Let the last output drain; some terminals never report EOF.
		select {
		case <-output:
		case <-time.After(500 * time.Millisecond):
		}
		_ = sendMessage(ctx, conn, streamMessage{Type: "exit", Code: code})
	case <-ctx.Done():
	}
	return nil
}

// serveTCP forwards to a port on this machine only, never to the network.
func (r *Runner) serveTCP(ctx context.Context, cancel context.CancelFunc, conn *websocket.Conn, req streamRequest) error {
	if !r.cfg.AllowTunnels {
		return errors.New("port forwarding is disabled on this agent (enable with --allow-tunnels)")
	}
	if req.Port < 1 || req.Port > 65535 {
		return errors.New("invalid port")
	}
	d := net.Dialer{Timeout: 5 * time.Second}
	sock, err := d.DialContext(ctx, "tcp", net.JoinHostPort("localhost", strconv.Itoa(req.Port)))
	if err != nil {
		return errors.New("nothing is listening on port " + strconv.Itoa(req.Port) + " of this device")
	}
	defer sock.Close()
	if req.Port == vncPort {
		go actions.WakeScreen(ctx) // a dark display would show nothing
	}
	if err := sendMessage(ctx, conn, streamMessage{Type: "ready"}); err != nil {
		return nil
	}
	nc := websocket.NetConn(ctx, conn, websocket.MessageBinary)
	go func() {
		_, _ = io.Copy(nc, sock)
		cancel()
	}()
	_, _ = io.Copy(sock, nc)
	return nil
}

func (r *Runner) serveDownload(ctx context.Context, conn *websocket.Conn, req streamRequest) error {
	f, size, err := r.browser.OpenRead(req.RootID, req.Path)
	if err != nil {
		return err
	}
	defer f.Close()
	if err := sendMessage(ctx, conn, streamMessage{Type: "ready", Size: size}); err != nil {
		return nil
	}
	sum := sha256.New()
	buf := make([]byte, chunkSize)
	src := io.LimitReader(f, size)
	for {
		n, err := src.Read(buf)
		if n > 0 {
			sum.Write(buf[:n])
			if werr := conn.Write(ctx, websocket.MessageBinary, buf[:n]); werr != nil {
				return nil
			}
		}
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
	}
	if err := sendMessage(ctx, conn, streamMessage{Type: "done", SHA256: hex.EncodeToString(sum.Sum(nil))}); err != nil {
		return nil
	}
	// Wait for the peer to close so queued data is not cut off.
	_, _, _ = conn.Read(ctx)
	return nil
}

func (r *Runner) serveUpload(ctx context.Context, conn *websocket.Conn, req streamRequest) error {
	up, err := r.browser.Create(req.RootID, req.Path, req.Overwrite)
	if err != nil {
		return err
	}
	defer up.Abort()
	if err := sendMessage(ctx, conn, streamMessage{Type: "ready"}); err != nil {
		return nil
	}
	for {
		typ, data, err := conn.Read(ctx)
		if err != nil {
			return nil
		}
		if typ == websocket.MessageBinary {
			if _, err := up.Write(data); err != nil {
				return err
			}
			continue
		}
		var m streamMessage
		if err := json.Unmarshal(data, &m); err != nil || m.Type != "done" {
			return errors.New("unexpected upload message")
		}
		if err := up.Commit(m.SHA256); err != nil {
			return err
		}
		_ = sendMessage(ctx, conn, streamMessage{Type: "ok"})
		_, _, _ = conn.Read(ctx)
		return nil
	}
}

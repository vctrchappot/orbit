package helper

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"time"
)

const (
	maxRequest  = 256 << 10
	maxResponse = 1 << 20
	callTimeout = 3 * time.Minute
)

// ErrNotInstalled means that no helper listens on this device.
var ErrNotInstalled = errors.New("the Orbit helper is not installed on this device")

// Listen opens the local socket for one user only.
func Listen(path string, cfg Config) (net.Listener, error) {
	if err := prepareSocketDir(filepath.Dir(path), cfg); err != nil {
		return nil, err
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	ln, err := net.Listen("unix", path)
	if err != nil {
		return nil, err
	}
	if err := restrictSocket(path, cfg); err != nil {
		ln.Close()
		return nil, fmt.Errorf("restrict the socket: %w", err)
	}
	return ln, nil
}

// Serve answers requests until the context ends. Each connection is one request.
func Serve(ctx context.Context, ln net.Listener, e *Engine, cfg Config, logger *slog.Logger) error {
	go func() {
		<-ctx.Done()
		ln.Close()
	}()
	slots := make(chan struct{}, 8)
	for {
		conn, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		select {
		case slots <- struct{}{}:
		default:
			conn.Close()
			continue
		}
		go func() {
			defer func() { <-slots; conn.Close() }()
			if err := checkPeer(conn, cfg); err != nil {
				logger.Warn("refused a local connection", "error", err)
				return
			}
			serveOne(ctx, conn, e)
		}()
	}
}

func serveOne(ctx context.Context, conn net.Conn, e *Engine) {
	_ = conn.SetReadDeadline(time.Now().Add(10 * time.Second))
	raw, err := bufio.NewReaderSize(io.LimitReader(conn, maxRequest), 4096).ReadBytes('\n')
	if err != nil {
		return
	}
	var req Request
	var res Response
	if err := strictJSON(raw, &req); err != nil {
		res = Response{Code: "bad_request", Message: "The request is malformed."}
	} else {
		ctx, cancel := context.WithTimeout(ctx, callTimeout)
		defer cancel()
		switch {
		case req.Op == "status":
			st := e.Status(ctx)
			res = Response{OK: true, Status: &st}
		case req.Op == "command" && req.Envelope != nil:
			res = e.Handle(ctx, *req.Envelope)
		default:
			res = Response{Code: "bad_request", Message: "Unknown request."}
		}
	}
	_ = conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
	_ = json.NewEncoder(conn).Encode(res)
}

// Call sends one request to the helper of this device.
func Call(ctx context.Context, path string, req Request) (Response, error) {
	conn, err := (&net.Dialer{Timeout: 3 * time.Second}).DialContext(ctx, "unix", path)
	if err != nil {
		if _, serr := os.Lstat(path); errors.Is(serr, os.ErrNotExist) {
			return Response{}, ErrNotInstalled
		}
		return Response{}, fmt.Errorf("the Orbit helper does not answer: %w", err)
	}
	defer conn.Close()
	deadline := time.Now().Add(callTimeout)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	_ = conn.SetDeadline(deadline)
	if err := json.NewEncoder(conn).Encode(req); err != nil {
		return Response{}, err
	}
	var res Response
	if err := json.NewDecoder(io.LimitReader(conn, maxResponse)).Decode(&res); err != nil {
		return Response{}, fmt.Errorf("the Orbit helper gave no answer: %w", err)
	}
	return res, nil
}

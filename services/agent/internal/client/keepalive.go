package client

import (
	"context"
	"time"

	"github.com/coder/websocket"
)

var (
	keepaliveInterval = 20 * time.Second
	keepaliveTimeout  = 10 * time.Second
)

// keepalive notices a connection that died silently, typically after sleep or a
// network change, where reads would otherwise block for many minutes.
func keepalive(ctx context.Context, conn *websocket.Conn, dead context.CancelFunc) {
	t := time.NewTicker(keepaliveInterval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			pingCtx, cancel := context.WithTimeout(ctx, keepaliveTimeout)
			err := conn.Ping(pingCtx)
			cancel()
			if err != nil {
				dead()
				return
			}
		}
	}
}

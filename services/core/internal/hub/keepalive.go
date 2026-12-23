package hub

import (
	"context"
	"time"

	"github.com/coder/websocket"
)

// Keepalive drops a peer that stops answering pings, for example a machine that
// lost power. The caller must keep reading from conn.
func Keepalive(ctx context.Context, conn *websocket.Conn, dead context.CancelFunc) {
	t := time.NewTicker(30 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			pingCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
			err := conn.Ping(pingCtx)
			cancel()
			if err != nil {
				dead()
				return
			}
		}
	}
}

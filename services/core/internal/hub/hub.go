package hub

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/vctr/compute-hub/services/core/internal/model"
)

var (
	ErrAgentOffline = errors.New("device agent is offline")
	ErrSendFailed   = errors.New("failed to send message to agent")
)

type agentConn struct {
	deviceID string
	conn     *websocket.Conn
	writeMu  sync.Mutex
	closed   chan struct{}
}

func (a *agentConn) sendJSON(ctx context.Context, msg any) error {
	b, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	a.writeMu.Lock()
	defer a.writeMu.Unlock()
	writeCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	return a.conn.Write(writeCtx, websocket.MessageText, b)
}

type subscriber struct {
	ch chan []byte
}

type pendingFileReq struct {
	deviceID string
	ch       chan model.FileResponsePayload
}

type Hub struct {
	logger *slog.Logger

	mu          sync.RWMutex
	agents      map[string]*agentConn
	subscribers map[*subscriber]struct{}
	pings       map[string]chan time.Time
	fileReqs    map[string]pendingFileReq
	infoReqs    sync.Map // request id -> pendingInfo

	pendingStreams map[string]pendingStream
	streams        map[string]*Stream
}

func New(logger *slog.Logger) *Hub {
	return &Hub{
		logger:      logger,
		agents:      make(map[string]*agentConn),
		subscribers: make(map[*subscriber]struct{}),
		pings:       make(map[string]chan time.Time),
		fileReqs:    make(map[string]pendingFileReq),

		pendingStreams: make(map[string]pendingStream),
		streams:        make(map[string]*Stream),
	}
}

func (h *Hub) RegisterAgent(deviceID string, conn *websocket.Conn) *agentConn {
	ac := &agentConn{
		deviceID: deviceID,
		conn:     conn,
		closed:   make(chan struct{}),
	}
	h.mu.Lock()
	prev := h.agents[deviceID]
	h.agents[deviceID] = ac
	h.mu.Unlock()

	if prev != nil {
		go func(c *websocket.Conn) {
			_ = c.Close(websocket.StatusNormalClosure, "replaced by new connection")
		}(prev.conn)
	}
	return ac
}

// UnregisterAgent removes ac only if it is still the active connection for deviceID.
// It is called once, when the connection has ended.
func (h *Hub) UnregisterAgent(ac *agentConn) bool {
	close(ac.closed)
	h.mu.Lock()
	defer h.mu.Unlock()
	if cur, ok := h.agents[ac.deviceID]; ok && cur == ac {
		delete(h.agents, ac.deviceID)
		return true
	}
	return false
}

func (h *Hub) IsAgentConnected(deviceID string) bool {
	h.mu.RLock()
	defer h.mu.RUnlock()
	_, ok := h.agents[deviceID]
	return ok
}

func (h *Hub) ConnectedCount() int {
	h.mu.RLock()
	defer h.mu.RUnlock()
	n := 0
	for key := range h.agents {
		if !isWorkloadSlot(key) {
			n++
		}
	}
	return n
}

func (h *Hub) RevokeAndDisconnect(deviceID string) {
	h.mu.Lock()
	ac := h.agents[deviceID]
	if ac != nil {
		delete(h.agents, deviceID)
	}
	h.mu.Unlock()
	h.CloseStreams(deviceID)

	if ac != nil {
		_ = ac.sendJSON(context.Background(), map[string]any{
			"type":      "revoked",
			"timestamp": time.Now().UTC(),
			"payload":   map[string]string{"reason": "agent credentials revoked"},
		})
		_ = ac.conn.CloseNow()
	}
}

func (h *Hub) SendToAgent(ctx context.Context, deviceID string, env map[string]any) error {
	h.mu.RLock()
	ac := h.agents[deviceID]
	h.mu.RUnlock()
	if ac == nil {
		return ErrAgentOffline
	}
	if err := ac.sendJSON(ctx, env); err != nil {
		h.logger.Warn("failed to send frame to agent", "device_id", deviceID, "error", err)
		return ErrSendFailed
	}
	return nil
}

func (h *Hub) PingAgent(ctx context.Context, deviceID, pingID string, timeout time.Duration) (time.Duration, error) {
	ch := make(chan time.Time, 1)
	h.mu.Lock()
	h.pings[pingID] = ch
	h.mu.Unlock()
	defer func() {
		h.mu.Lock()
		delete(h.pings, pingID)
		h.mu.Unlock()
	}()

	start := time.Now()
	if err := h.SendToAgent(ctx, deviceID, map[string]any{
		"type":      "ping",
		"id":        pingID,
		"timestamp": start.UTC(),
	}); err != nil {
		return 0, err
	}

	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case recv := <-ch:
		return recv.Sub(start), nil
	case <-timer.C:
		return 0, errors.New("agent ping timed out")
	case <-ctx.Done():
		return 0, ctx.Err()
	}
}

func (h *Hub) ResolvePong(pingID string) {
	h.mu.RLock()
	ch := h.pings[pingID]
	h.mu.RUnlock()
	if ch != nil {
		select {
		case ch <- time.Now():
		default:
		}
	}
}

func (h *Hub) SendFileRequest(ctx context.Context, deviceID, reqID string, req model.FileRequestPayload, timeout time.Duration) (model.FileResponsePayload, error) {
	ch := make(chan model.FileResponsePayload, 1)
	h.mu.Lock()
	h.fileReqs[reqID] = pendingFileReq{deviceID: deviceID, ch: ch}
	h.mu.Unlock()
	defer func() {
		h.mu.Lock()
		delete(h.fileReqs, reqID)
		h.mu.Unlock()
	}()

	if err := h.SendToAgent(ctx, deviceID, map[string]any{
		"type":      "file_request",
		"id":        reqID,
		"timestamp": time.Now().UTC(),
		"payload":   req,
	}); err != nil {
		return model.FileResponsePayload{}, err
	}

	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case resp := <-ch:
		return resp, nil
	case <-timer.C:
		return model.FileResponsePayload{}, errors.New("agent file request timed out")
	case <-ctx.Done():
		return model.FileResponsePayload{}, ctx.Err()
	}
}

// ResolveFileResponse delivers a response only if it comes from the device that was queried.
func (h *Hub) ResolveFileResponse(deviceID, reqID string, resp model.FileResponsePayload) {
	h.mu.RLock()
	pending, ok := h.fileReqs[reqID]
	h.mu.RUnlock()
	if !ok || pending.deviceID != deviceID {
		return
	}
	select {
	case pending.ch <- resp:
	default:
	}
}

// ---------- Dashboard Event Subscribers ----------

func (h *Hub) Subscribe() (ch <-chan []byte, unsubscribe func()) {
	sub := &subscriber{ch: make(chan []byte, 64)}
	h.mu.Lock()
	h.subscribers[sub] = struct{}{}
	h.mu.Unlock()

	return sub.ch, func() {
		h.mu.Lock()
		if _, ok := h.subscribers[sub]; ok {
			delete(h.subscribers, sub)
			close(sub.ch)
		}
		h.mu.Unlock()
	}
}

func (h *Hub) Broadcast(eventType string, payload any) {
	ev := model.Event{
		Type:      eventType,
		Timestamp: time.Now().UTC(),
		Payload:   payload,
	}
	b, err := json.Marshal(ev)
	if err != nil {
		h.logger.Error("failed to marshal event", "type", eventType, "error", err)
		return
	}
	h.mu.RLock()
	defer h.mu.RUnlock()
	for sub := range h.subscribers {
		select {
		case sub.ch <- b:
		default:
			// Drop slow consumer event instead of blocking control plane.
		}
	}
}

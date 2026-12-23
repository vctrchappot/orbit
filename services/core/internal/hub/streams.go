package hub

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"time"

	"github.com/coder/websocket"
)

// Stream is a data connection an agent opened for one terminal, forward or
// transfer. Close releases the agent's HTTP request.
type Stream struct {
	Conn     *websocket.Conn
	DeviceID string
	Size     int64 // announced by the agent for downloads

	id   string
	hub  *Hub
	once sync.Once
	done chan struct{}
}

func (s *Stream) Done() <-chan struct{} { return s.done }

func (s *Stream) Close() {
	s.once.Do(func() {
		s.hub.mu.Lock()
		delete(s.hub.streams, s.id)
		s.hub.mu.Unlock()
		_ = s.Conn.Close(websocket.StatusNormalClosure, "closed")
		close(s.done)
	})
}

// StreamMessage is a control frame on a stream.
type StreamMessage struct {
	Type    string `json:"type"`
	Message string `json:"message,omitempty"`
	Size    int64  `json:"size,omitempty"`
	SHA256  string `json:"sha256,omitempty"`
	Code    int    `json:"code"`
}

var streamOpenTimeout = 15 * time.Second

// OpenStream asks the agent to dial back and waits until it is ready. request is
// the stream_open payload; id must be unguessable.
func (h *Hub) OpenStream(ctx context.Context, deviceID, id string, request map[string]any) (*Stream, error) {
	ch := make(chan *Stream, 1)
	h.mu.Lock()
	h.pendingStreams[id] = pendingStream{deviceID: deviceID, ch: ch}
	h.mu.Unlock()
	defer func() {
		h.mu.Lock()
		delete(h.pendingStreams, id)
		h.mu.Unlock()
	}()

	if err := h.SendToAgent(ctx, deviceID, map[string]any{
		"type": "stream_open", "id": id, "timestamp": time.Now().UTC(), "payload": request,
	}); err != nil {
		return nil, err
	}

	wait, cancel := context.WithTimeout(ctx, streamOpenTimeout)
	defer cancel()
	var s *Stream
	select {
	case s = <-ch:
	case <-wait.Done():
		return nil, errors.New("the agent did not open the connection in time")
	}
	_, data, err := s.Conn.Read(wait)
	if err != nil {
		s.Close()
		return nil, errors.New("the agent closed the connection")
	}
	var m StreamMessage
	if err := json.Unmarshal(data, &m); err != nil || m.Type != "ready" {
		s.Close()
		if m.Message != "" {
			return nil, errors.New(m.Message)
		}
		return nil, errors.New("unexpected answer from the agent")
	}
	s.Size = m.Size
	return s, nil
}

// AttachStream hands an agent's connection to whoever is waiting for id. It
// returns nil unless that exact device was asked to open it.
func (h *Hub) AttachStream(deviceID, id string, conn *websocket.Conn) *Stream {
	h.mu.Lock()
	defer h.mu.Unlock()
	p, ok := h.pendingStreams[id]
	if !ok || p.deviceID != deviceID {
		return nil
	}
	delete(h.pendingStreams, id)
	s := &Stream{Conn: conn, DeviceID: deviceID, id: id, hub: h, done: make(chan struct{})}
	h.streams[id] = s
	p.ch <- s
	return s
}

// CloseStreams ends every open stream of a device, for example on revocation.
func (h *Hub) CloseStreams(deviceID string) {
	h.mu.RLock()
	var list []*Stream
	for _, s := range h.streams {
		if s.DeviceID == deviceID {
			list = append(list, s)
		}
	}
	h.mu.RUnlock()
	for _, s := range list {
		s.Close()
	}
}

type pendingStream struct {
	deviceID string
	ch       chan *Stream
}

// ActiveStreams counts open terminals, screen views and transfers of a device.
func (h *Hub) ActiveStreams(deviceID string) int {
	h.mu.RLock()
	defer h.mu.RUnlock()
	n := 0
	for _, s := range h.streams {
		if s.DeviceID == deviceID {
			n++
		}
	}
	return n
}

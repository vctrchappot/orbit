package hub

import (
	"context"
	"encoding/json"
	"errors"
	"time"
)

// RequestInfo asks an agent one of its fixed read-only questions.
func (h *Hub) RequestInfo(ctx context.Context, deviceID, reqID, kind string, timeout time.Duration) (json.RawMessage, error) {
	return h.Request(ctx, deviceID, reqID, kind, nil, timeout)
}

// Request is RequestInfo with parameters, such as a signed command for the helper.
func (h *Hub) Request(ctx context.Context, deviceID, reqID, kind string, params any, timeout time.Duration) (json.RawMessage, error) {
	payload := map[string]any{"kind": kind}
	if params != nil {
		payload["params"] = params
	}
	ch := make(chan json.RawMessage, 1)
	h.infoReqs.Store(reqID, pendingInfo{deviceID: deviceID, ch: ch})
	defer h.infoReqs.Delete(reqID)
	h.mu.RLock()
	ac := h.agents[deviceID]
	h.mu.RUnlock()
	if ac == nil {
		return nil, ErrAgentOffline
	}
	if err := h.SendToAgent(ctx, deviceID, map[string]any{
		"type": "info_request", "id": reqID, "timestamp": time.Now().UTC(), "payload": payload,
	}); err != nil {
		return nil, err
	}
	select {
	case raw := <-ch:
		return raw, nil
	case <-ac.closed: // it asks nobody any more, so do not keep people waiting
		return nil, ErrAgentOffline
	case <-time.After(timeout):
		return nil, errors.New("agent did not answer")
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

type pendingInfo struct {
	deviceID string
	ch       chan json.RawMessage
}

// ResolveInfo delivers an answer from the device that was asked.
func (h *Hub) ResolveInfo(deviceID, reqID string, raw json.RawMessage) {
	v, ok := h.infoReqs.Load(reqID)
	if p, _ := v.(pendingInfo); ok && p.deviceID == deviceID {
		select {
		case p.ch <- raw:
		default:
		}
	}
}

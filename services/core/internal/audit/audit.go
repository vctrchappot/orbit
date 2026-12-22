package audit

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"strings"

	"github.com/vctr/compute-hub/services/core/internal/model"
)

type Writer interface {
	InsertAuditLog(ctx context.Context, entry Entry) (model.AuditLog, error)
}

type Entry struct {
	ActorUserID  *string
	ActorEmail   string
	ActorType    string // "user", "agent", "system", "mcp"
	DeviceID     *string
	Action       string
	ResourceType string
	ResourceID   string
	Outcome      string // "success", "failure", "denied"
	IPAddress    string
	UserAgent    string
	Details      map[string]any
}

type Recorder struct {
	writer  Writer
	logger  *slog.Logger
	onEvent func(model.AuditLog)
}

func NewRecorder(writer Writer, logger *slog.Logger, onEvent func(model.AuditLog)) *Recorder {
	return &Recorder{writer: writer, logger: logger, onEvent: onEvent}
}

func (r *Recorder) Record(ctx context.Context, entry Entry) {
	if entry.ActorType == "" {
		entry.ActorType = "system"
	}
	if entry.Outcome == "" {
		entry.Outcome = "success"
	}
	rec, err := r.writer.InsertAuditLog(ctx, entry)
	if err != nil {
		r.logger.Error("failed to persist audit log", "action", entry.Action, "error", err)
		return
	}
	r.logger.Info("audit",
		"action", rec.Action,
		"outcome", rec.Outcome,
		"actor_type", rec.ActorType,
		"actor_email", rec.ActorEmail,
		"resource_type", rec.ResourceType,
		"resource_id", rec.ResourceID,
	)
	if r.onEvent != nil {
		r.onEvent(rec)
	}
}

func ClientIP(r *http.Request) string {
	// Only trust remote addr directly; proxy headers should only be enabled when behind a trusted proxy.
	host := r.RemoteAddr
	if idx := strings.LastIndex(host, ":"); idx > 0 {
		host = host[:idx]
	}
	return strings.Trim(host, "[]")
}

func MarshalDetails(m map[string]any) json.RawMessage {
	if len(m) == 0 {
		return json.RawMessage("{}")
	}
	b, err := json.Marshal(m)
	if err != nil {
		return json.RawMessage("{}")
	}
	return b
}

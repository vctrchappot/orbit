package audit

import (
	"context"
	"encoding/json"
	"log/slog"
	"net"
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
	ActorType    string // "user", "agent", "system", "mcp", "service"
	DeviceID     *string
	Action       string
	ResourceType string
	ResourceID   string
	Outcome      string // "success", "failure", "denied"
	IPAddress    string
	UserAgent    string
	Details      map[string]any
	// ServiceAccountID is the account that this is about. An entry about a workload
	// gets that of its owner without being told.
	ServiceAccountID string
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

// ClientIP is the caller's address. X-Forwarded-For is believed only when the
// request comes from this machine, where Tailscale Serve and the gateway run.
func ClientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = strings.Trim(r.RemoteAddr, "[]")
	}
	if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
		parts := strings.Split(r.Header.Get("X-Forwarded-For"), ",")
		if last := net.ParseIP(strings.TrimSpace(parts[len(parts)-1])); last != nil {
			return last.String()
		}
	}
	return host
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

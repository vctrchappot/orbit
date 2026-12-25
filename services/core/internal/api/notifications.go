package api

// What a user hears from Orbit: subscribed browsers, muted kinds, quiet hours.

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/vctr/compute-hub/services/core/internal/audit"
	"github.com/vctr/compute-hub/services/core/internal/model"
	"github.com/vctr/compute-hub/services/core/internal/notify"
	"github.com/vctr/compute-hub/services/core/internal/push"
	"github.com/vctr/compute-hub/services/core/internal/store"
)

const maxSubscriptions = 10

func (s *Server) newNotify() *notify.Service {
	n := &notify.Service{
		Store: s.store, Hub: s.hub, Webhook: s.cfg.NotifyWebhookURL, Logger: s.logger,
		Now: time.Now, RetryAfter: 20 * time.Second,
	}
	path := s.cfg.PushKeyPath
	if path == "" {
		path = filepath.Join(filepath.Dir(s.cfg.DBPath), "push.key")
	}
	client, err := push.New(path, s.cfg.PushContact)
	if err != nil {
		s.logger.Error("push messages are off: the key could not be prepared", "error", err)
		return n
	}
	n.Push = client
	return n
}

func (s *Server) registerNotificationRoutes() {
	// A signed-in person only: the settings belong to a user and a browser.
	handle := func(pattern string, fn http.HandlerFunc) {
		s.mux.Handle(pattern, s.requireSession(model.RoleViewer, fn))
	}
	handle("GET /api/v1/notifications", s.handleNotifications)
	handle("PUT /api/v1/notifications/preferences", s.handleSetNotificationPrefs)
	handle("POST /api/v1/notifications/subscriptions", s.handleSubscribe)
	handle("DELETE /api/v1/notifications/subscriptions/{id}", s.handleUnsubscribe)
	handle("POST /api/v1/notifications/subscriptions/{id}/test", s.handleTestNotification)
}

func (s *Server) handleNotifications(w http.ResponseWriter, r *http.Request) {
	u := userFromCtx(r)
	prefs, err1 := s.store.NotificationPrefs(r.Context(), u.ID)
	subs, err2 := s.store.PushSubscriptions(r.Context(), u.ID)
	recent, err3 := s.store.Notifications(r.Context(), 30)
	if err := errors.Join(err1, err2, err3); err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to load the notifications")
		return
	}
	key := ""
	if s.notify.Push != nil {
		key = s.notify.Push.PublicKey()
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"public_key": key, "preferences": prefs, "subscriptions": subs, "recent": recent,
		"kinds": model.NotifyKinds, "server_timezone": time.Now().Format("MST"),
	})
}

func (s *Server) handleSetNotificationPrefs(w http.ResponseWriter, r *http.Request) {
	var p model.NotificationPrefs
	if err := decodeJSON(r, &p); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_body", "Invalid JSON payload")
		return
	}
	muted := []string{}
	for _, k := range model.NotifyKinds {
		if slices.Contains(p.Muted, k) {
			muted = append(muted, k)
		}
	}
	p.Muted = muted
	clock := func(v string) bool {
		_, err := time.Parse("15:04", v)
		return err == nil && len(v) == 5
	}
	if (p.QuietFrom != "" || p.QuietTo != "") && (!clock(p.QuietFrom) || !clock(p.QuietTo) || p.QuietFrom == p.QuietTo) {
		writeError(w, http.StatusBadRequest, "invalid_quiet_hours", "Quiet hours need two different times")
		return
	}
	if err := s.store.SetNotificationPrefs(r.Context(), userFromCtx(r).ID, p); err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to save")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"preferences": p})
}

func (s *Server) auditPush(r *http.Request, action, id, label string) {
	u := userFromCtx(r)
	s.audit.Record(r.Context(), audit.Entry{
		ActorUserID: &u.ID, ActorEmail: u.Email, ActorType: "user", Action: action, ResourceType: "push_subscription",
		ResourceID: id, Outcome: "success", IPAddress: audit.ClientIP(r), UserAgent: r.UserAgent(), Details: map[string]any{"name": label},
	})
}

func (s *Server) handleSubscribe(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Endpoint string `json:"endpoint"`
		Keys     struct {
			P256dh string `json:"p256dh"`
			Auth   string `json:"auth"`
		} `json:"keys"`
		Label string `json:"label"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_body", "Invalid JSON payload")
		return
	}
	if s.notify.Push == nil {
		writeError(w, http.StatusServiceUnavailable, "push_unavailable", "Push messages are not available on this server")
		return
	}
	sub := push.Subscription{Endpoint: req.Endpoint, P256dh: req.Keys.P256dh, Auth: req.Keys.Auth}
	if err := sub.Validate(); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_subscription", "Push messages cannot be turned on here: "+err.Error())
		return
	}
	u := userFromCtx(r)
	sum := sha256.Sum256([]byte(req.Endpoint))
	id := hex.EncodeToString(sum[:16])
	existing, err := s.store.PushSubscriptions(r.Context(), u.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to load the devices")
		return
	}
	if len(existing) >= maxSubscriptions && !slices.ContainsFunc(existing, func(p model.PushSubscription) bool { return p.ID == id }) {
		writeError(w, http.StatusConflict, "too_many", "Too many devices receive messages. Remove one first.")
		return
	}
	label := []rune(strings.TrimSpace(req.Label))
	if len(label) == 0 {
		label = []rune("Browser")
	}
	p := model.PushSubscription{
		ID: id, UserID: u.ID, Endpoint: req.Endpoint, P256dh: req.Keys.P256dh, Auth: req.Keys.Auth,
		Label: string(label[:min(len(label), 60)]),
	}
	if err := s.store.SavePushSubscription(r.Context(), p); err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to save")
		return
	}
	s.auditPush(r, "push.subscribed", id, p.Label)
	writeJSON(w, http.StatusCreated, map[string]any{"id": id})
}

func (s *Server) ownSubscription(w http.ResponseWriter, r *http.Request) (model.PushSubscription, bool) {
	list, err := s.store.PushSubscriptions(r.Context(), userFromCtx(r).ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to load the devices")
		return model.PushSubscription{}, false
	}
	for _, p := range list {
		if p.ID == r.PathValue("id") {
			return p, true
		}
	}
	writeError(w, http.StatusNotFound, "not_found", "This device receives no messages")
	return model.PushSubscription{}, false
}

func (s *Server) handleUnsubscribe(w http.ResponseWriter, r *http.Request) {
	p, ok := s.ownSubscription(w, r)
	if !ok {
		return
	}
	if err := s.store.DeletePushSubscription(r.Context(), p.UserID, p.ID); err != nil && !errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to remove")
		return
	}
	s.auditPush(r, "push.unsubscribed", p.ID, p.Label)
	w.WriteHeader(http.StatusNoContent)
}

// handleTestNotification sends right away, also during quiet hours, and says
// what the push service answered.
func (s *Server) handleTestNotification(w http.ResponseWriter, r *http.Request) {
	p, ok := s.ownSubscription(w, r)
	if !ok {
		return
	}
	if s.notify.Push == nil {
		writeError(w, http.StatusServiceUnavailable, "push_unavailable", "Push messages are not available on this server")
		return
	}
	n := model.Notification{Title: "Orbit can reach you", Body: "Messages arrive on this device.", URL: "/settings#notifications", CreatedAt: time.Now()}
	err := s.notify.PushNow(r.Context(), p, n)
	switch {
	case errors.Is(err, push.ErrGone):
		writeError(w, http.StatusGone, "subscription_gone", "This device no longer accepts messages. Turn them on again there.")
	case err != nil:
		writeError(w, http.StatusBadGateway, "push_failed", "Not delivered: "+err.Error())
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}

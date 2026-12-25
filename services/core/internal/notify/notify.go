// Package notify brings one message to everyone who wants it: to open pages, to
// an optional webhook, and as push messages to subscribed browsers.
package notify

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/vctr/compute-hub/services/core/internal/hub"
	"github.com/vctr/compute-hub/services/core/internal/model"
	"github.com/vctr/compute-hub/services/core/internal/push"
	"github.com/vctr/compute-hub/services/core/internal/store"
)

// ttl is how long a push service keeps a message for a device that is off.
const ttl = 24 * time.Hour

// Sender delivers one encrypted message; push.Client is the real one.
type Sender interface {
	PublicKey() string
	Send(ctx context.Context, sub push.Subscription, payload []byte, topic string, ttl time.Duration) error
}

// Message is what to say. Messages with the same Topic replace each other, so
// that "disk full" and "disk fine again" do not pile up.
type Message struct {
	Kind  string
	Title string
	Body  string
	URL   string // path within Orbit
	Topic string
}

type Service struct {
	Store   *store.Store
	Hub     *hub.Hub
	Webhook string
	Push    Sender // nil when push is not available
	Logger  *slog.Logger
	// Now and RetryAfter are changed by tests.
	Now        func() time.Time
	RetryAfter time.Duration

	pending sync.WaitGroup
}

// Send records and delivers a message. The error is the webhook's; everything
// else has happened regardless.
func (s *Service) Send(ctx context.Context, m Message) error {
	ctx = context.WithoutCancel(ctx)
	n, err := s.Store.AddNotification(ctx, model.Notification{Kind: m.Kind, Title: m.Title, Body: m.Body, URL: m.URL})
	if err != nil {
		s.Logger.Warn("notification could not be stored", "error", err)
	}
	s.Hub.Broadcast("notification.created", n)
	if err == nil && s.Push != nil {
		s.deliver(ctx, n, m.Topic)
	}
	if s.Webhook == "" {
		return nil
	}
	return s.postWebhook(ctx, n)
}

// Wait returns when every started delivery has ended.
func (s *Service) Wait() { s.pending.Wait() }

func (s *Service) deliver(ctx context.Context, n model.Notification, topic string) {
	users, err := s.Store.PushUsers(ctx)
	if err != nil {
		s.Logger.Warn("push users could not be loaded", "error", err)
		return
	}
	for _, user := range users {
		prefs, err := s.Store.NotificationPrefs(ctx, user)
		if err != nil {
			s.Logger.Warn("notification settings could not be loaded", "error", err)
			continue
		}
		switch {
		case slices.Contains(prefs.Muted, n.Kind):
		case Quiet(prefs, s.Now()):
			_ = s.Store.HoldNotification(ctx, user, n.ID)
		default:
			s.pushTo(ctx, user, n, topic)
		}
	}
}

// Quiet reports whether now lies in a user's quiet hours.
func Quiet(p model.NotificationPrefs, now time.Time) bool {
	from, err1 := time.Parse("15:04", p.QuietFrom)
	to, err2 := time.Parse("15:04", p.QuietTo)
	if err1 != nil || err2 != nil || from.Equal(to) {
		return false
	}
	min := func(t time.Time) int { return t.Hour()*60 + t.Minute() }
	a, b, cur := min(from), min(to), min(now)
	if a < b {
		return cur >= a && cur < b
	}
	return cur >= a || cur < b
}

// ReleaseHeld sends what was held back once a user's quiet hours are over: a
// single message as it is, several as one summary.
func (s *Service) ReleaseHeld(ctx context.Context) {
	if s.Push == nil {
		return
	}
	users, err := s.Store.HeldUsers(ctx)
	if err != nil {
		return
	}
	for _, user := range users {
		prefs, err := s.Store.NotificationPrefs(ctx, user)
		if err != nil || Quiet(prefs, s.Now()) {
			continue
		}
		held, err := s.Store.TakeHeld(ctx, user)
		if err != nil {
			s.Logger.Warn("held messages could not be loaded", "error", err)
		}
		switch len(held) {
		case 0:
		case 1:
			s.pushTo(ctx, user, held[0], "")
		default:
			s.pushTo(ctx, user, summary(held), "")
		}
	}
}

func summary(held []model.Notification) model.Notification {
	const shown = 4
	lines := []string{}
	for _, n := range held[max(0, len(held)-shown):] {
		lines = append(lines, n.Title)
	}
	if more := len(held) - shown; more > 0 {
		lines = append(lines, fmt.Sprintf("and %d earlier", more))
	}
	last := held[len(held)-1]
	return model.Notification{
		ID: last.ID, Title: fmt.Sprintf("%d messages from the quiet hours", len(held)),
		Body: strings.Join(lines, "\n"), URL: "/settings#notifications", CreatedAt: last.CreatedAt,
	}
}

func (s *Service) pushTo(ctx context.Context, user string, n model.Notification, topic string) {
	subs, err := s.Store.PushSubscriptions(ctx, user)
	if err != nil {
		s.Logger.Warn("push subscriptions could not be loaded", "error", err)
		return
	}
	for _, sub := range subs {
		s.pending.Add(1)
		go func() {
			defer s.pending.Done()
			_ = s.pushOne(ctx, sub, n, topic, 3)
		}()
	}
}

// PushNow sends to one browser without any retry or quiet hours.
func (s *Service) PushNow(ctx context.Context, sub model.PushSubscription, n model.Notification) error {
	return s.pushOne(ctx, sub, n, "", 1)
}

// pushOne sends to one browser, trying again when the push service is busy, and
// records the result. A subscription that has ended is removed.
func (s *Service) pushOne(ctx context.Context, sub model.PushSubscription, n model.Notification, topic string, tries int) error {
	payload, err := json.Marshal(map[string]any{
		"title": cut(n.Title, 120), "body": cut(n.Body, 600), "url": n.URL, "tag": topic, "at": n.CreatedAt.UnixMilli(),
	})
	if err != nil {
		return err
	}
	to := push.Subscription{Endpoint: sub.Endpoint, P256dh: sub.P256dh, Auth: sub.Auth}
	for try := 1; ; try++ {
		err = s.Push.Send(ctx, to, payload, topic, ttl)
		var se *push.SendError
		if err == nil || try == tries || !errors.As(err, &se) || !se.Retry {
			break
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Duration(try) * s.RetryAfter):
		}
	}
	switch {
	case errors.Is(err, push.ErrGone):
		_ = s.Store.DeletePushSubscription(ctx, sub.UserID, sub.ID)
	case err != nil:
		s.Logger.Warn("push message was not delivered", "browser", sub.Label, "error", err)
		_ = s.Store.SetPushResult(ctx, sub.ID, err.Error())
	default:
		_ = s.Store.SetPushResult(ctx, sub.ID, "")
	}
	return err
}

func cut(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n-1]) + "…"
	}
	return s
}

func (s *Service) postWebhook(ctx context.Context, n model.Notification) error {
	b, err := json.Marshal(map[string]any{
		"title": n.Title, "message": n.Body, "kind": n.Kind, "url": n.URL, "timestamp": time.Now().UTC(),
	})
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.Webhook, bytes.NewReader(b))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return fmt.Errorf("webhook returned HTTP %d", resp.StatusCode)
	}
	return nil
}

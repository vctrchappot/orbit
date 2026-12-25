package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/vctr/compute-hub/services/core/internal/model"
)

// keepNotifications is how many messages the history holds.
const keepNotifications = 500

func (s *Store) AddNotification(ctx context.Context, n model.Notification) (model.Notification, error) {
	n.CreatedAt = time.Now().UTC()
	res, err := s.db.ExecContext(ctx, `INSERT INTO notifications (kind, title, body, url, created_at) VALUES (?, ?, ?, ?, ?)`,
		n.Kind, n.Title, n.Body, n.URL, formatTime(n.CreatedAt))
	if err != nil {
		return n, err
	}
	if n.ID, err = res.LastInsertId(); err != nil {
		return n, err
	}
	_, err = s.db.ExecContext(ctx, `DELETE FROM notifications WHERE id <= ?`, n.ID-keepNotifications)
	return n, err
}

func (s *Store) notifications(ctx context.Context, query string, args ...any) ([]model.Notification, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT n.id, n.kind, n.title, n.body, n.url, n.created_at FROM notifications n `+query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.Notification{}
	for rows.Next() {
		var n model.Notification
		var at string
		if err := rows.Scan(&n.ID, &n.Kind, &n.Title, &n.Body, &n.URL, &at); err != nil {
			return nil, err
		}
		n.CreatedAt = parseTime(at)
		out = append(out, n)
	}
	return out, rows.Err()
}

// Notifications returns the latest messages, newest first.
func (s *Store) Notifications(ctx context.Context, limit int) ([]model.Notification, error) {
	return s.notifications(ctx, `ORDER BY n.id DESC LIMIT ?`, limit)
}

func (s *Store) HoldNotification(ctx context.Context, userID string, id int64) error {
	_, err := s.db.ExecContext(ctx, `INSERT OR IGNORE INTO push_held (user_id, notification_id) VALUES (?, ?)`, userID, id)
	return err
}

// TakeHeld returns a user's waiting messages, oldest first, and forgets them.
func (s *Store) TakeHeld(ctx context.Context, userID string) ([]model.Notification, error) {
	held, err := s.notifications(ctx, `JOIN push_held h ON h.notification_id = n.id WHERE h.user_id = ? ORDER BY n.id`, userID)
	if err != nil || len(held) == 0 {
		return nil, err
	}
	_, err = s.db.ExecContext(ctx, `DELETE FROM push_held WHERE user_id = ? AND notification_id <= ?`, userID, held[len(held)-1].ID)
	return held, err
}

// HeldUsers lists the users with waiting messages.
func (s *Store) HeldUsers(ctx context.Context) ([]string, error) {
	return s.strings(ctx, `SELECT DISTINCT user_id FROM push_held`)
}

// PushUsers lists the users with at least one subscribed browser.
func (s *Store) PushUsers(ctx context.Context) ([]string, error) {
	return s.strings(ctx, `SELECT DISTINCT user_id FROM push_subscriptions`)
}

func (s *Store) strings(ctx context.Context, query string, args ...any) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var v string
		if err := rows.Scan(&v); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

func (s *Store) SavePushSubscription(ctx context.Context, p model.PushSubscription) error {
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO push_subscriptions (id, user_id, endpoint, p256dh, auth, label, created_at) VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET user_id = excluded.user_id, p256dh = excluded.p256dh, auth = excluded.auth,
			label = excluded.label, last_error = ''`,
		p.ID, p.UserID, p.Endpoint, p.P256dh, p.Auth, p.Label, formatTime(time.Now()))
	return err
}

func (s *Store) PushSubscriptions(ctx context.Context, userID string) ([]model.PushSubscription, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, user_id, endpoint, p256dh, auth, label, created_at, delivered_at, last_error
		FROM push_subscriptions WHERE user_id = ? ORDER BY created_at`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.PushSubscription{}
	for rows.Next() {
		var p model.PushSubscription
		var created, delivered string
		if err := rows.Scan(&p.ID, &p.UserID, &p.Endpoint, &p.P256dh, &p.Auth, &p.Label, &created, &delivered, &p.LastError); err != nil {
			return nil, err
		}
		p.CreatedAt = parseTime(created)
		if delivered != "" {
			t := parseTime(delivered)
			p.DeliveredAt = &t
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// DeletePushSubscription removes one of the user's own subscriptions.
func (s *Store) DeletePushSubscription(ctx context.Context, userID, id string) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM push_subscriptions WHERE id = ? AND user_id = ?`, id, userID)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err == nil && n == 0 {
		return ErrNotFound
	}
	return nil
}

// SetPushResult records how the last delivery went; an empty text is a success.
func (s *Store) SetPushResult(ctx context.Context, id, failure string) error {
	if failure != "" {
		_, err := s.db.ExecContext(ctx, `UPDATE push_subscriptions SET last_error = ? WHERE id = ?`, clip(failure, 300), id)
		return err
	}
	_, err := s.db.ExecContext(ctx, `UPDATE push_subscriptions SET last_error = '', delivered_at = ? WHERE id = ?`, formatTime(time.Now()), id)
	return err
}

func (s *Store) NotificationPrefs(ctx context.Context, userID string) (model.NotificationPrefs, error) {
	p := model.NotificationPrefs{Muted: []string{}}
	var muted string
	err := s.db.QueryRowContext(ctx, `SELECT muted_json, quiet_from, quiet_to FROM notification_prefs WHERE user_id = ?`, userID).
		Scan(&muted, &p.QuietFrom, &p.QuietTo)
	if errors.Is(err, sql.ErrNoRows) {
		return p, nil
	}
	if err != nil {
		return p, err
	}
	return p, json.Unmarshal([]byte(muted), &p.Muted)
}

func (s *Store) SetNotificationPrefs(ctx context.Context, userID string, p model.NotificationPrefs) error {
	muted, err := json.Marshal(p.Muted)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `
		INSERT INTO notification_prefs (user_id, muted_json, quiet_from, quiet_to) VALUES (?, ?, ?, ?)
		ON CONFLICT(user_id) DO UPDATE SET muted_json = excluded.muted_json, quiet_from = excluded.quiet_from, quiet_to = excluded.quiet_to`,
		userID, string(muted), p.QuietFrom, p.QuietTo)
	return err
}

// AlertState is a problem that was seen, and whether it was reported.
type AlertState struct {
	Key      string
	Since    time.Time
	Notified bool
}

func (s *Store) AlertStates(ctx context.Context) (map[string]AlertState, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT key, since, notified FROM alert_states`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]AlertState{}
	for rows.Next() {
		var a AlertState
		var since string
		if err := rows.Scan(&a.Key, &since, &a.Notified); err != nil {
			return nil, err
		}
		a.Since = parseTime(since)
		out[a.Key] = a
	}
	return out, rows.Err()
}

func (s *Store) SetAlertState(ctx context.Context, a AlertState) error {
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO alert_states (key, since, notified) VALUES (?, ?, ?)
		ON CONFLICT(key) DO UPDATE SET since = excluded.since, notified = excluded.notified`, a.Key, formatTime(a.Since), a.Notified)
	return err
}

func (s *Store) ClearAlertState(ctx context.Context, key string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM alert_states WHERE key = ?`, key)
	return err
}

// ServerState reads a small value the server keeps for itself; "" if unset.
func (s *Store) ServerState(ctx context.Context, key string) (string, error) {
	var v string
	err := s.db.QueryRowContext(ctx, `SELECT value FROM server_state WHERE key = ?`, key).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return v, err
}

func (s *Store) SetServerState(ctx context.Context, key, value string) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO server_state (key, value) VALUES (?, ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value`, key, value)
	return err
}

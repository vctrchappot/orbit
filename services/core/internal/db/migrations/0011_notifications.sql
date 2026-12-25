-- Messages Orbit sends, the browsers that receive them as push messages, and
-- what each user wants to hear about.
CREATE TABLE notifications (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    kind       TEXT NOT NULL,
    title      TEXT NOT NULL,
    body       TEXT NOT NULL DEFAULT '',
    url        TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL
);

CREATE TABLE push_subscriptions (
    id           TEXT PRIMARY KEY, -- hash of the endpoint
    user_id      TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    endpoint     TEXT NOT NULL,
    p256dh       TEXT NOT NULL,
    auth         TEXT NOT NULL,
    label        TEXT NOT NULL,
    created_at   TEXT NOT NULL,
    delivered_at TEXT NOT NULL DEFAULT '',
    last_error   TEXT NOT NULL DEFAULT ''
);
CREATE INDEX idx_push_subscriptions_user ON push_subscriptions(user_id);

CREATE TABLE notification_prefs (
    user_id    TEXT PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    muted_json TEXT NOT NULL DEFAULT '[]',
    quiet_from TEXT NOT NULL DEFAULT '', -- HH:MM, server time
    quiet_to   TEXT NOT NULL DEFAULT ''
);

-- Messages waiting for the end of a user's quiet hours.
CREATE TABLE push_held (
    user_id         TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    notification_id INTEGER NOT NULL REFERENCES notifications(id) ON DELETE CASCADE,
    PRIMARY KEY (user_id, notification_id)
);

-- Problems already reported, so that a restart does not report them again.
CREATE TABLE alert_states (
    key      TEXT PRIMARY KEY,
    since    TEXT NOT NULL,
    notified INTEGER NOT NULL DEFAULT 0
);

CREATE TABLE server_state (
    key   TEXT PRIMARY KEY,
    value TEXT NOT NULL
);

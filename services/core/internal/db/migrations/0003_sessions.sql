CREATE TABLE IF NOT EXISTS remote_sessions (
    id TEXT PRIMARY KEY,
    device_id TEXT NOT NULL REFERENCES devices(id) ON DELETE CASCADE,
    user_id TEXT REFERENCES users(id) ON DELETE SET NULL,
    user_email TEXT NOT NULL DEFAULT '',
    kind TEXT NOT NULL CHECK (kind IN ('ssh', 'rdp', 'vnc', 'moonlight')),
    target_host TEXT NOT NULL,
    target_port INTEGER NOT NULL DEFAULT 22,
    ssh_username TEXT NOT NULL DEFAULT '',
    status TEXT NOT NULL CHECK (status IN ('pending', 'active', 'closed', 'terminated', 'failed')),
    error_message TEXT NOT NULL DEFAULT '',
    started_at TEXT NOT NULL,
    ended_at TEXT,
    duration_seconds INTEGER
);

CREATE INDEX IF NOT EXISTS idx_remote_sessions_device_time
    ON remote_sessions(device_id, started_at DESC);
CREATE INDEX IF NOT EXISTS idx_remote_sessions_status
    ON remote_sessions(status, started_at DESC);

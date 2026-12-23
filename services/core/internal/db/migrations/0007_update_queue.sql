-- Agent updates the owner asked for. A device that is offline gets it when it
-- next connects; the outcome is read from the linked action and the reported version.
CREATE TABLE IF NOT EXISTS update_queue (
    device_id TEXT PRIMARY KEY REFERENCES devices(id) ON DELETE CASCADE,
    target_version TEXT NOT NULL,
    action_id TEXT NOT NULL DEFAULT '',
    requested_by_user_id TEXT REFERENCES users(id) ON DELETE SET NULL,
    requested_by_email TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL
);

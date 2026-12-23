-- Owner-defined grouping of devices.
CREATE TABLE IF NOT EXISTS device_labels (
    device_id TEXT PRIMARY KEY REFERENCES devices(id) ON DELETE CASCADE,
    group_name TEXT NOT NULL DEFAULT '',
    tags_json TEXT NOT NULL DEFAULT '[]'
);
-- Services that should keep running and are restarted when they stop.
CREATE TABLE IF NOT EXISTS service_watches (
    device_id TEXT NOT NULL REFERENCES devices(id) ON DELETE CASCADE,
    service TEXT NOT NULL,
    target TEXT NOT NULL DEFAULT '',
    attempts INTEGER NOT NULL DEFAULT 0,
    last_attempt_at TEXT NOT NULL DEFAULT '',
    PRIMARY KEY (device_id, service, target)
);

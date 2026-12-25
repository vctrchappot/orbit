-- Why a device did not report for a while, as its agent found out afterwards.
-- Without a device: core itself did not run.
CREATE TABLE device_pauses (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    device_id TEXT REFERENCES devices(id) ON DELETE CASCADE,
    from_at TEXT NOT NULL,
    to_at TEXT NOT NULL,
    kind TEXT NOT NULL,
    cause TEXT NOT NULL DEFAULT '',
    caused_by TEXT NOT NULL DEFAULT '',
    UNIQUE (device_id, from_at, kind)
);
CREATE INDEX idx_device_pauses_to ON device_pauses(to_at);

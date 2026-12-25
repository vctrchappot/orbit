-- Containers that Orbit runs for people, such as game servers.

-- The second identity of a device: the locked account that runs its containers.
-- It has its own token and never becomes a device of its own. Setup tokens live
-- here too, so that one can never enroll a device, nor the other way around.
CREATE TABLE workload_accounts (
    device_id        TEXT PRIMARY KEY REFERENCES devices(id) ON DELETE CASCADE,
    setup_hash       TEXT UNIQUE,
    setup_expires_at TEXT,
    token_hash       TEXT UNIQUE,
    token_prefix     TEXT NOT NULL DEFAULT '',
    enrolled_at      TEXT
);

-- What should run. What really runs is only ever reported by the device.
CREATE TABLE workloads (
    id              TEXT PRIMARY KEY,
    device_id       TEXT NOT NULL REFERENCES devices(id) ON DELETE CASCADE,
    name            TEXT NOT NULL,
    template        TEXT NOT NULL DEFAULT '',
    wanted          TEXT NOT NULL CHECK (wanted IN ('running', 'stopped', 'removed')),
    delete_data     INTEGER NOT NULL DEFAULT 0,
    revision        INTEGER NOT NULL DEFAULT 1,
    edited          INTEGER NOT NULL DEFAULT 0,
    containers_json TEXT NOT NULL,
    access_json     TEXT NOT NULL DEFAULT '[]',
    created_by      TEXT NOT NULL DEFAULT '',
    created_at      TEXT NOT NULL,
    updated_at      TEXT NOT NULL
);
CREATE INDEX idx_workloads_device ON workloads(device_id);

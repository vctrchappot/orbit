-- Security & access management: what devices report, changes to their SSH and
-- firewall settings, SSH keys, profiles, and rules that narrow what roles may do.
ALTER TABLE users ADD COLUMN disabled_at TEXT NOT NULL DEFAULT '';

CREATE TABLE security_reports (
    device_id    TEXT PRIMARY KEY REFERENCES devices(id) ON DELETE CASCADE,
    report_json  TEXT NOT NULL,
    collected_at TEXT NOT NULL
);

-- Keys, administrators and open ports that were already seen on a device, so
-- that only new ones are reported.
CREATE TABLE security_seen (
    device_id     TEXT NOT NULL REFERENCES devices(id) ON DELETE CASCADE,
    kind          TEXT NOT NULL,
    value         TEXT NOT NULL,
    first_seen_at TEXT NOT NULL,
    PRIMARY KEY (device_id, kind, value)
);

CREATE TABLE security_changes (
    id                   TEXT PRIMARY KEY,
    device_id            TEXT NOT NULL REFERENCES devices(id) ON DELETE CASCADE,
    kind                 TEXT NOT NULL, -- change or restore
    mode                 TEXT NOT NULL, -- helper or manual
    status               TEXT NOT NULL,
    change_json          TEXT NOT NULL DEFAULT '{}',
    backup_id            TEXT NOT NULL DEFAULT '',
    steps_json           TEXT NOT NULL DEFAULT '[]',
    checks_json          TEXT NOT NULL DEFAULT '[]',
    message              TEXT NOT NULL DEFAULT '',
    requested_by_user_id TEXT NOT NULL DEFAULT '',
    requested_by_email   TEXT NOT NULL DEFAULT '',
    deadline             TEXT NOT NULL DEFAULT '',
    created_at           TEXT NOT NULL,
    updated_at           TEXT NOT NULL
);
CREATE INDEX idx_security_changes_device ON security_changes(device_id, created_at);

CREATE TABLE security_policies (
    id            TEXT PRIMARY KEY,
    name          TEXT NOT NULL,
    description   TEXT NOT NULL DEFAULT '',
    settings_json TEXT NOT NULL,
    created_at    TEXT NOT NULL,
    updated_at    TEXT NOT NULL
);

-- policy_id is a stored profile or a built-in one.
CREATE TABLE security_assignments (
    device_id   TEXT PRIMARY KEY REFERENCES devices(id) ON DELETE CASCADE,
    policy_id   TEXT NOT NULL,
    assigned_at TEXT NOT NULL
);

-- Public keys only. The private halves never reach the server.
CREATE TABLE ssh_keys (
    id               TEXT PRIMARY KEY,
    label            TEXT NOT NULL,
    public_key       TEXT NOT NULL,
    fingerprint      TEXT NOT NULL UNIQUE,
    key_type         TEXT NOT NULL,
    from_json        TEXT NOT NULL DEFAULT '[]',
    expires_at       TEXT NOT NULL DEFAULT '',
    revoked_at       TEXT NOT NULL DEFAULT '',
    replaced_by      TEXT NOT NULL DEFAULT '',
    created_by_email TEXT NOT NULL DEFAULT '',
    created_at       TEXT NOT NULL
);

CREATE TABLE ssh_key_devices (
    key_id    TEXT NOT NULL REFERENCES ssh_keys(id) ON DELETE CASCADE,
    device_id TEXT NOT NULL REFERENCES devices(id) ON DELETE CASCADE,
    state     TEXT NOT NULL, -- pending, active, removing or removed
    message   TEXT NOT NULL DEFAULT '',
    synced_at TEXT NOT NULL DEFAULT '',
    PRIMARY KEY (key_id, device_id)
);

-- A rule takes permissions away from a role or a user, on one device or all.
CREATE TABLE access_rules (
    id               TEXT PRIMARY KEY,
    device_id        TEXT REFERENCES devices(id) ON DELETE CASCADE,
    user_id          TEXT REFERENCES users(id) ON DELETE CASCADE,
    role             TEXT NOT NULL DEFAULT '',
    denied_json      TEXT NOT NULL,
    created_by_email TEXT NOT NULL DEFAULT '',
    created_at       TEXT NOT NULL
);

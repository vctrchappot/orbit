-- Other systems that run workloads here through the Service API. It is off until
-- an administrator turns it on.
CREATE TABLE service_api (
    id      INTEGER PRIMARY KEY CHECK (id = 1),
    enabled INTEGER NOT NULL DEFAULT 0
);
INSERT INTO service_api (id, enabled) VALUES (1, 0);

-- sponsor_id is the administrator who vouches for the account. It can do nothing
-- without one, and nothing that this person may not do.
CREATE TABLE service_accounts (
    id            TEXT PRIMARY KEY,
    name          TEXT NOT NULL UNIQUE COLLATE NOCASE,
    sponsor_id    TEXT REFERENCES users(id) ON DELETE SET NULL,
    disabled      INTEGER NOT NULL DEFAULT 0,
    scopes_json   TEXT NOT NULL,
    networks_json TEXT NOT NULL,
    devices_json  TEXT NOT NULL,
    quota_json    TEXT NOT NULL,
    created_at    TEXT NOT NULL,
    updated_at    TEXT NOT NULL
);

CREATE TABLE service_credentials (
    id                 TEXT PRIMARY KEY,
    service_account_id TEXT NOT NULL REFERENCES service_accounts(id) ON DELETE CASCADE,
    label              TEXT NOT NULL DEFAULT '',
    token_hash         TEXT NOT NULL UNIQUE,
    token_prefix       TEXT NOT NULL,
    expires_at         TEXT NOT NULL,
    last_used_at       TEXT,
    revoked_at         TEXT,
    created_by         TEXT NOT NULL DEFAULT '',
    created_at         TEXT NOT NULL
);
CREATE INDEX idx_service_credentials_account ON service_credentials(service_account_id);

-- What a service wants to run. The specification never changes; an administrator
-- decides about it once.
CREATE TABLE service_blueprints (
    id                 TEXT PRIMARY KEY,
    service_account_id TEXT NOT NULL REFERENCES service_accounts(id) ON DELETE CASCADE,
    name               TEXT NOT NULL,
    version            TEXT NOT NULL,
    spec_json          TEXT NOT NULL,
    status             TEXT NOT NULL CHECK (status IN ('pending', 'approved', 'rejected', 'revoked')),
    note               TEXT NOT NULL DEFAULT '',
    decided_by         TEXT NOT NULL DEFAULT '',
    decided_at         TEXT,
    created_at         TEXT NOT NULL,
    UNIQUE (service_account_id, name, version)
);

-- Which logins on devices belong to a service. The password is on the device only.
CREATE TABLE service_registries (
    device_id          TEXT NOT NULL REFERENCES devices(id) ON DELETE CASCADE,
    host               TEXT NOT NULL,
    username           TEXT NOT NULL,
    service_account_id TEXT NOT NULL REFERENCES service_accounts(id) ON DELETE CASCADE,
    PRIMARY KEY (device_id, host)
);

-- A workload without an account belongs to the people who use Orbit.
ALTER TABLE workloads ADD COLUMN service_account_id TEXT REFERENCES service_accounts(id) ON DELETE SET NULL;
ALTER TABLE workloads ADD COLUMN reference TEXT NOT NULL DEFAULT '';
ALTER TABLE workloads ADD COLUMN blueprint_id TEXT NOT NULL DEFAULT '';
-- The blueprint to go back to when the running update fails.
ALTER TABLE workloads ADD COLUMN blueprint_before TEXT NOT NULL DEFAULT '';
CREATE UNIQUE INDEX idx_workloads_reference ON workloads(service_account_id, reference) WHERE service_account_id IS NOT NULL;

-- The audit log learns a new kind of actor, which its CHECK can only do in a new table.
CREATE TABLE audit_logs_new (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    actor_user_id TEXT,
    actor_email TEXT NOT NULL DEFAULT '',
    actor_type TEXT NOT NULL CHECK (actor_type IN ('user', 'agent', 'system', 'mcp', 'service')),
    device_id TEXT,
    action TEXT NOT NULL,
    resource_type TEXT NOT NULL DEFAULT '',
    resource_id TEXT NOT NULL DEFAULT '',
    outcome TEXT NOT NULL CHECK (outcome IN ('success', 'failure', 'denied')),
    ip_address TEXT NOT NULL DEFAULT '',
    user_agent TEXT NOT NULL DEFAULT '',
    details_json TEXT NOT NULL DEFAULT '{}',
    created_at TEXT NOT NULL,
    -- Whom it is about: the account that did it, or that owns the workload.
    service_account_id TEXT
);
INSERT INTO audit_logs_new (id, actor_user_id, actor_email, actor_type, device_id, action, resource_type, resource_id, outcome, ip_address, user_agent, details_json, created_at)
    SELECT id, actor_user_id, actor_email, actor_type, device_id, action, resource_type, resource_id, outcome, ip_address, user_agent, details_json, created_at FROM audit_logs;
DROP TABLE audit_logs;
ALTER TABLE audit_logs_new RENAME TO audit_logs;
CREATE INDEX idx_audit_logs_time ON audit_logs(created_at DESC);
CREATE INDEX idx_audit_logs_device ON audit_logs(device_id, created_at DESC);
CREATE INDEX idx_audit_logs_service ON audit_logs(service_account_id, id) WHERE service_account_id IS NOT NULL;

-- GitHub Actions jobs, the one-job runners Orbit starts for them, and which
-- devices may take them.
CREATE TABLE ci_jobs (
    id          INTEGER PRIMARY KEY, -- GitHub job id
    repo        TEXT NOT NULL,
    run_id      INTEGER NOT NULL,
    name        TEXT NOT NULL,
    workflow    TEXT NOT NULL DEFAULT '',
    branch      TEXT NOT NULL DEFAULT '',
    url         TEXT NOT NULL DEFAULT '',
    labels      TEXT NOT NULL,
    status      TEXT NOT NULL,
    conclusion  TEXT NOT NULL DEFAULT '',
    runner_name TEXT NOT NULL DEFAULT '',
    note        TEXT NOT NULL DEFAULT '',
    queued_at   TEXT NOT NULL,
    updated_at  TEXT NOT NULL
);

CREATE TABLE ci_runners (
    name        TEXT PRIMARY KEY,
    device_id   TEXT NOT NULL REFERENCES devices(id) ON DELETE CASCADE,
    github_id   INTEGER NOT NULL DEFAULT 0,
    repo        TEXT NOT NULL,
    labels      TEXT NOT NULL,
    cpus        INTEGER NOT NULL,
    memory_mb   INTEGER NOT NULL,
    status      TEXT NOT NULL, -- starting | running | done | failed
    message     TEXT NOT NULL DEFAULT '',
    created_at  TEXT NOT NULL,
    finished_at TEXT
);
CREATE INDEX idx_ci_runners_status ON ci_runners(status);

CREATE TABLE ci_logs (
    runner TEXT NOT NULL REFERENCES ci_runners(name) ON DELETE CASCADE,
    seq    INTEGER NOT NULL,
    line   TEXT NOT NULL,
    PRIMARY KEY (runner, seq)
);

CREATE TABLE ci_nodes (
    device_id TEXT PRIMARY KEY REFERENCES devices(id) ON DELETE CASCADE,
    enabled   INTEGER NOT NULL DEFAULT 1,
    -- NULL: decide by whether the device is the machine the server runs on.
    primary_node INTEGER,
    woken_at  TEXT
);

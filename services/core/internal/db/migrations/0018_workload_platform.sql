-- The versions that ran before, newest first, so that a person can go back.
ALTER TABLE workloads ADD COLUMN history_json TEXT;

-- Applications that administrators saved to install them again. No secret has its
-- value here, only its name.
CREATE TABLE workload_templates (
    id              TEXT PRIMARY KEY,
    name            TEXT NOT NULL,
    description     TEXT NOT NULL DEFAULT '',
    containers_json TEXT NOT NULL,
    access_json     TEXT NOT NULL DEFAULT '[]',
    created_by      TEXT NOT NULL DEFAULT '',
    created_at      TEXT NOT NULL,
    updated_at      TEXT NOT NULL
);

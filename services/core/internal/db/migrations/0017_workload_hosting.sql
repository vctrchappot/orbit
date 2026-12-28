-- An update that the device still has to prove, and how the last one ended.
ALTER TABLE workloads ADD COLUMN update_json TEXT;
ALTER TABLE workloads ADD COLUMN last_update_json TEXT;
-- Set once a workload is gone from its device while its data stayed there. It is
-- no wish any more, but everything needed to bring it back or to delete the data.
ALTER TABLE workloads ADD COLUMN kept_at TEXT;

-- What each workload used, one row a minute, pruned with the other metrics. Sums
-- are over the samples of that minute; CPU is 100 for one processor core.
CREATE TABLE workload_minutes (
    workload_id TEXT NOT NULL REFERENCES workloads(id) ON DELETE CASCADE,
    minute      INTEGER NOT NULL, -- unix time / 60
    samples     INTEGER NOT NULL,
    cpu_sum     REAL NOT NULL,
    cpu_max     REAL NOT NULL,
    memory_sum  REAL NOT NULL,
    memory_max  REAL NOT NULL,
    network_sum REAL NOT NULL, -- bytes a second, both directions
    PRIMARY KEY (workload_id, minute)
) WITHOUT ROWID;
CREATE INDEX idx_workload_minutes_time ON workload_minutes(minute);

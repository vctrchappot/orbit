-- Power draw and energy. Kinds say what a number means and are never mixed:
--   wall      a meter at the socket: everything the device takes
--   system    a sensor in the device: everything behind the power supply
--   estimate  calculated from the load with two values the owner entered
--   parts     processor and graphics only, so less than the device uses
-- Watt-seconds and the seconds they cover are added up while samples arrive.
-- Time without samples stays empty.

-- One row a minute for the charts, pruned with the other metrics.
CREATE TABLE energy_minutes (
    device_id    TEXT NOT NULL REFERENCES devices(id) ON DELETE CASCADE,
    minute       INTEGER NOT NULL, -- unix time / 60
    kind         TEXT NOT NULL CHECK (kind IN ('wall', 'system', 'estimate', 'parts')),
    watt_seconds REAL NOT NULL,
    seconds      REAL NOT NULL,
    min_watts    REAL NOT NULL,
    max_watts    REAL NOT NULL,
    PRIMARY KEY (device_id, minute, kind)
) WITHOUT ROWID;
CREATE INDEX idx_energy_minutes_time ON energy_minutes(minute);

-- One row an hour and state, kept for good: at most 2 MB per device and year.
CREATE TABLE energy_hours (
    device_id    TEXT NOT NULL REFERENCES devices(id) ON DELETE CASCADE,
    hour         INTEGER NOT NULL, -- unix time / 3600
    kind         TEXT NOT NULL CHECK (kind IN ('wall', 'system', 'estimate', 'parts')),
    state        TEXT NOT NULL CHECK (state IN ('idle', 'load', 'job', 'off', 'unknown')),
    watt_seconds REAL NOT NULL,
    seconds      REAL NOT NULL,
    min_watts    REAL NOT NULL,
    max_watts    REAL NOT NULL,
    PRIMARY KEY (device_id, hour, kind, state)
) WITHOUT ROWID;

-- A new price applies from its day on, so past costs stay as they were.
CREATE TABLE energy_tariffs (
    valid_from  TEXT PRIMARY KEY, -- YYYY-MM-DD
    chf_per_kwh REAL NOT NULL CHECK (chf_per_kwh >= 0)
);

-- Tokens for meters are not here but in a file of their own, out of backups.
CREATE TABLE energy_settings (
    device_id     TEXT PRIMARY KEY REFERENCES devices(id) ON DELETE CASCADE,
    idle_watts    REAL,
    max_watts     REAL,
    meter_kind    TEXT NOT NULL DEFAULT '',
    meter_address TEXT NOT NULL DEFAULT '',
    meter_entity  TEXT NOT NULL DEFAULT ''
);

CREATE INDEX idx_jobs_running ON jobs(status) WHERE status = 'running';

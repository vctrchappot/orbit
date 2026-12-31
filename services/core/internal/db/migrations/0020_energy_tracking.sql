CREATE TABLE energy_tracking (id INTEGER PRIMARY KEY CHECK(id=1), enabled INTEGER NOT NULL);
INSERT INTO energy_tracking VALUES (1,0);
CREATE TABLE energy_calibration (
 device_id TEXT PRIMARY KEY REFERENCES devices(id) ON DELETE CASCADE,
 gain REAL NOT NULL, battery_gain REAL NOT NULL
);
ALTER TABLE energy_minutes ADD COLUMN uncertainty INTEGER;
ALTER TABLE energy_hours ADD COLUMN uncertainty INTEGER;

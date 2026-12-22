-- v0.3: GPU telemetry history, service adapter state, retention-friendly index.

ALTER TABLE device_metrics ADD COLUMN gpu_usage_percent REAL;
ALTER TABLE device_metrics ADD COLUMN gpu_memory_used_bytes INTEGER;
ALTER TABLE device_metrics ADD COLUMN gpu_temperature_c REAL;

ALTER TABLE devices ADD COLUMN services_json TEXT NOT NULL DEFAULT '[]';
ALTER TABLE devices ADD COLUMN services_updated_at TEXT;

-- Retention pruning deletes by time across all devices.
CREATE INDEX IF NOT EXISTS idx_device_metrics_time ON device_metrics(recorded_at);

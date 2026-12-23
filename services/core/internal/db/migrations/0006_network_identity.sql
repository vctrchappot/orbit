-- Who set the wake address: the agent may refine its own, never the owner's.
ALTER TABLE devices ADD COLUMN mac_source TEXT NOT NULL DEFAULT 'auto';
-- Stable per-machine identifier so re-enrolling keeps the same device record.
ALTER TABLE devices ADD COLUMN machine_id TEXT NOT NULL DEFAULT '';
CREATE INDEX IF NOT EXISTS idx_devices_machine_id ON devices(machine_id);

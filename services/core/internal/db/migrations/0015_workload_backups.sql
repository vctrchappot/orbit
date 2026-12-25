-- The hour of the daily backup, in the device's own time. NULL means none. The
-- backups themselves are on the device, which is asked for them.
ALTER TABLE workloads ADD COLUMN backup_hour INTEGER;
UPDATE workloads SET backup_hour = 4;

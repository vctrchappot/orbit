-- Event/time triggers and run conditions for workflows (automations).
ALTER TABLE workflows ADD COLUMN trigger_json TEXT NOT NULL DEFAULT '';
ALTER TABLE workflows ADD COLUMN conditions_json TEXT NOT NULL DEFAULT '';

DROP INDEX events_unredacted;
ALTER TABLE events DROP COLUMN event_json;
ALTER TABLE events DROP COLUMN event_json_redacted;

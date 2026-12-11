ALTER TABLE events ADD COLUMN event_json JSONB NULL;
ALTER TABLE events ADD COLUMN event_json_redacted BOOLEAN NOT NULL DEFAULT false;

-- This index matches the `SELECT` query that finds old events to redact.
CREATE INDEX events_unredacted ON events (event_id) WHERE event_json IS NOT NULL AND event_json_redacted = false;

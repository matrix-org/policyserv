ALTER TABLE events ALTER COLUMN first_seen_ts SET DEFAULT NOW(); -- NOW() uses the system's timezone

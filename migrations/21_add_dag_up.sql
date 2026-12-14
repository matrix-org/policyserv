-- The underlying structure of a Linearized-Accepted DAG (LA-DAG) is actually a doubly linked list, not a true DAG. This
-- means we're having to store nodes (actual data) and connect them with edges (arrows between nodes). We combine both
-- edges and nodes into a single table for ease of use.
--
-- LA-DAG has two types of nodes:
--  1. Events (keyed by event IDs). Just the ones that are "accepted" into the room (ie: not spammy).
--  2. Current state. By being somewhat immutable, an LA-DAG can drift from the real current state in the room. It can
--     correct this over time though by recording the current "accepted" state in the room (see event groups table).
--     This node type (keyed by event_group_id) can also be used when event ID history is compressed to improve lookup
--     performance.
--     TODO: Decide if compression actually works
CREATE TABLE room_ladag (
    room_id TEXT NOT NULL,
    edge_id BIGINT GENERATED ALWAYS AS IDENTITY NOT NULL,
    prev_edge_id BIGINT NULL, -- NULL for start of LA-DAG, NOT NULL otherwise
    next_edge_id BIGINT NULL, -- NULL for end of LA-DAG, NOT NULL otherwise
    event_id TEXT NULL, -- if this node is for an event (it normally is)
    event_group_id TEXT NULL, -- if this node is for tracking current accepted state (or compressed event ID history)
    first_seen_ts TIMESTAMP NOT NULL DEFAULT NOW()
);

CREATE UNIQUE INDEX room_ladag_room_id_edge_id ON room_ladag (room_id, edge_id); -- Primary key
CREATE INDEX room_ladag_room_id_next_edge_id ON room_ladag (room_id, next_edge_id); -- Lookup performance (find tail/end of LA-DAG)
CREATE INDEX room_ladag_room_id_prev_edge_id ON room_ladag (room_id, prev_edge_id); -- Lookup performance (find head/start of LA-DAG)
CREATE INDEX room_ladag_room_id_event_id ON room_ladag (room_id, event_id) WHERE event_id IS NOT NULL; -- Lookup performance (find event_id node)

CREATE SEQUENCE event_groups_seq;

-- Creates a structure similar to the following:
--
-- | room_id | group_id | group_event_row_id | event_id |
-- |---------|----------|--------------------|----------|
-- | !room_a |        1 |                  1 | $event_a |
-- | !room_a |        1 |                  2 | $event_b |
-- | !room_a |        2 |                  3 | $event_c |
-- | !room_b |        3 |                  4 | $event_d |
--
-- This should be interpreted as Room A having 2 groups, with the first of those groups having 2 events, and Room B
-- having 1 group with one event. Room A's second group has just one event. It would be less confusing if `group_id`
-- and `group_event_row_id` were relative to the room, though then we'd need to do extra work to ensure we're not
-- about to duplicate a group ID (or use a relatively bulky index to do that for us). Instead, we use a sequence to
-- ensure we always get a unique value.
--
-- Through use of this table, we can store "current" state in the room, or compress parts of the LA-DAG into a single
-- record, making it faster to loop over the LA-DAG.
CREATE TABLE event_groups (
    room_id TEXT NOT NULL,
    group_id BIGINT NOT NULL,
    group_event_row_id BIGINT GENERATED ALWAYS AS IDENTITY NOT NULL,
    event_id TEXT NOT NULL
);

-- Instead of creating bulky indexes, we create utility functions to manage data safety in the table.
-- Some things we want to protect ourselves from include:
--  - Accidental loops/cycles
--  - Generally invalid references (no prev_edge_id when there should be one, etc)
--  - Forgetting to update the next_edge_id
--  - Generally invalid node data (no event_id or event_group_id at all)

-- Note: functions run within the transaction they're called from, so locks persist until the caller commits.

CREATE OR REPLACE FUNCTION ladag_lock(
    room_id TEXT
) RETURNS VOID AS $$
BEGIN
    /*
     SELECT ladag_lock(room_id);

     Locks the LA-DAG for the given room ID. The caller must commit their transaction to unlock the room's LA-DAG.
     */

    -- We use an advisory lock to block against new insertions as well as existing updates. Our normal lock options
    -- are for the whole table or existing rows only, not net-new rows.
    SELECT pg_advisory_xact_lock(hashtextextended(format('la-dag.%s', room_id)));
END;
$$ LANGUAGE plpgsql;

CREATE OR REPLACE FUNCTION ladag_create(
       room_id TEXT,
       create_event_id TEXT
) RETURNS VOID AS $$
DECLARE
    existing_id TEXT;
BEGIN
    /*
     SELECT ladag_create(room_id, create_event_id);

     Creates a new LA-DAG for a room using the given `m.room.create` event ID. The create event must already
     be known in the `events` table (spammy or non-spammy).

     Raises if the create event doesn't exist or the room already has an LA-DAG.

     Note:
      - This acquires a lock on the room's LA-DAG. Commit the transaction to clear the lock.
      - The `type` of the create event is not checked. Ensure it's an `m.room.create` event before calling.
     */

    -- Acquire a lock, mostly to prevent concurrent creates
    SELECT ladag_lock(room_id);

    -- Verify the create event exists
    SELECT event_id INTO existing_id FROM events WHERE event_id = create_event_id;
    IF existing_id IS NULL THEN
        RAISE EXCEPTION 'Room % create event % does not exist', room_id, create_event_id;
    END IF;

    -- Try to insert the new LA-DAG edge (conflicts will automatically raise exceptions)
    INSERT INTO room_ladag (room_id, event_id) VALUES (room_id, create_event_id);
END;
$$ LANGUAGE plpgsql;

CREATE OR REPLACE PROCEDURE ladag_append_event( -- procedure for transaction management
    room_id TEXT,
    event_id TEXT
) AS $$
DECLARE
    existing_event_id TEXT;
    existing_edge_id BIGINT;
    new_edge_id BIGINT;
BEGIN
    /*
     CALL ladag_append_event(room_id, event_id);

     Appends an existing event to the room's LA-DAG. The event must already be known in the `events` table (spammy or
     non-spammy). The event is appended to the end of the LA-DAG.

     Raises if the event doesn't exist, the LA-DAG doesn't exist, or if the node/edge already exists.
     */

    -- Acquire a lock to prevent concurrent appends (breaking the linear nature of the list)
    SELECT ladag_lock(room_id);

    -- Verify the event exists
    SELECT events.event_id INTO existing_event_id FROM events WHERE events.event_id = ladag_append_event.event_id;
    IF existing_event_id IS NULL THEN
        RAISE EXCEPTION 'Event % in % does not exist', event_id, room_id;
    END IF;

    -- Verify the edge/node doesn't already exist
    SELECT edge_id INTO existing_edge_id FROM room_ladag
    WHERE room_ladag.room_id = ladag_append_event.room_id AND room_ladag.event_id = ladag_append_event.event_id;
    IF existing_edge_id IS NOT NULL THEN
        RAISE EXCEPTION 'Event % in % is already added to the DAG', event_id, room_id;
    END IF;

    -- Find (and verify) we have a previous node to attach to
    SELECT edge_id INTO existing_edge_id FROM room_ladag
    WHERE room_ladag.room_id = ladag_append_event.room_id AND next_edge_id IS NULL;
    IF existing_edge_id IS NULL THEN
        RAISE EXCEPTION 'No LA-DAG for % available', room_id;
    END IF;

    -- Because we're in a transaction, we can do the update and insert safely
    INSERT INTO room_ladag (room_id, prev_edge_id, event_id)
    VALUES (ladag_append_event.room_id, existing_edge_id, ladag_append_event.event_id)
    RETURNING edge_id INTO new_edge_id;

    UPDATE room_ladag SET next_edge_id = new_edge_id WHERE edge_id = existing_edge_id AND room_id = ladag_append_event.room_id;

    -- Commit to clear lock and persist LA-DAG changes
    COMMIT;
END;
$$ LANGUAGE plpgsql;

-- TODO: Procedure for appending an event group
-- TODO: Procedure for compressing events in an LA-DAG
-- TODO: Function for getting LA-DAG history around an event (for filter use), including current end of the list
-- TODO: Down script
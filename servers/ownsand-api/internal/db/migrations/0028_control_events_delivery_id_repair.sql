-- SPDX-License-Identifier: FSL-1.1-ALv2
--
-- Forward repair of control events that migration 0006 left without a
-- delivery_id. Migration 0006 adds the column, backfills delivery_id =
-- event_id and installs the trigger that assigns the delivery_id of every
-- later event. Its backfill UPDATE runs in the transaction of the migration
-- runner, which inherits the session default isolation level. Under
-- REPEATABLE READ, the transaction takes its snapshot at ALTER TABLE, before
-- the statement gets its lock. When a writer of the previous release has an
-- open transaction that wrote control_events, ALTER TABLE waits for it, and
-- the event that the writer commits during that wait is not in the snapshot
-- of the backfill. No trigger existed when the writer inserted the row, so
-- the row keeps a NULL delivery_id. A poll by delivery_id and the janitor
-- never select such a row, so the event is never delivered and never
-- deleted.
--
-- Migration 0006 is not edited, because a migration is immutable once it has
-- reached main (see internal/db). This migration repairs every database that
-- has applied 0006, whether the upgrade went through the race or not:
--
--   * A repaired row takes the next value of control_events_delivery_id_seq,
--     in event_id order, and never its own event_id. A value from the
--     sequence is above every delivery_id that exists, so the repair changes
--     no assigned delivery_id, cannot collide with one and is not below the
--     cursor of a lease holder that already runs. A lease holder therefore
--     delivers the event that it missed, and the janitor keeps the row until
--     the cursor passes it. An event_id as delivery_id could be below the
--     cursor and be deleted without delivery.
--   * The sequence only moves forward. It is raised above the largest
--     delivery_id when it is behind, so the repaired rows and every later
--     insert get a unique value above the maximum.
--   * LOCK TABLE is the first statement, because a statement that reads data
--     takes the snapshot of a REPEATABLE READ transaction before it waits for
--     a lock, and LOCK TABLE does not. The lock conflicts with concurrent
--     inserts, so an open writer transaction commits before the repair reads
--     the table, and the repair sees every committed event whatever the
--     default isolation level is. A writer that starts later waits for this
--     transaction and then fires the trigger.
--   * The advisory lock is the lock of the trigger of migration 0006. Taking
--     it keeps the order of the sequence values consistent with the commit
--     order of the writers, as 0006 documents.
--
-- A database without NULL delivery_id values keeps every row and its
-- sequence position.

-- +goose Up

LOCK TABLE control_events IN SHARE ROW EXCLUSIVE MODE;

SELECT pg_advisory_xact_lock(x'6f776e5f6374'::bigint);

-- The next delivery_id is above every assigned value. The sequence is never
-- moved back: when it is already further ahead, it keeps its value.
SELECT setval('control_events_delivery_id_seq', GREATEST(
    COALESCE(max(delivery_id), 0) + 1,
    (SELECT CASE WHEN is_called THEN last_value + 1 ELSE last_value END FROM control_events_delivery_id_seq)
), false) FROM control_events;

-- +goose StatementBegin
DO $$
DECLARE
    missed record;
BEGIN
    FOR missed IN SELECT event_id FROM control_events WHERE delivery_id IS NULL ORDER BY event_id LOOP
        UPDATE control_events SET delivery_id = nextval('control_events_delivery_id_seq')
            WHERE event_id = missed.event_id;
    END LOOP;
END;
$$;
-- +goose StatementEnd

-- SPDX-License-Identifier: FSL-1.1-ALv2

-- +goose Up

ALTER TABLE snapshots ADD COLUMN export_started_at timestamptz,
    ADD COLUMN export_timed_out boolean NOT NULL DEFAULT false;

-- 2 is SNAPSHOT_EXPORT_STATE_EXPORTING.
CREATE INDEX snapshots_export_started_at_idx ON snapshots (export_started_at, snapshot_id) WHERE export_state = 2;

-- A rollback release omits the timestamp. Clear it when an attempt ends
-- or when an older writer replaces an active attempt without setting the
-- new time. Current claims always leave EXPORTING before replacing an
-- active attempt, so an explicit new timestamp is preserved even when
-- two claims use the same clock reading.
-- Every new claim clears the timeout fence of the prior attempt.
-- +goose StatementBegin
CREATE FUNCTION reset_snapshot_export_deadline() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.export_state = 2 THEN
        NEW.export_timed_out := false;
        IF OLD.export_started_at IS NOT DISTINCT FROM NEW.export_started_at THEN
            NEW.export_started_at := NULL;
        END IF;
    ELSE
        NEW.export_started_at := NULL;
    END IF;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd

CREATE TRIGGER reset_snapshot_export_deadline
    BEFORE UPDATE OF export_state, export_command_id ON snapshots FOR EACH ROW
    WHEN ((OLD.export_state = 2 AND NEW.export_state <> 2) OR
        (NEW.export_state = 2 AND OLD.export_command_id IS DISTINCT FROM NEW.export_command_id))
    EXECUTE FUNCTION reset_snapshot_export_deadline();

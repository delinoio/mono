-- SPDX-License-Identifier: FSL-1.1-ALv2

-- +goose Up

ALTER TABLE snapshots ADD COLUMN export_started_at timestamptz;

-- A channel can still have an old transfer for this snapshot even after
-- another holder started or finished an export. Keep each fence independent
-- of the snapshot's current export command. Channel IDs are never reused.
CREATE TABLE snapshot_export_expired_channels (
    snapshot_id uuid NOT NULL REFERENCES snapshots(snapshot_id) ON DELETE CASCADE,
    channel_id uuid,
    device_id uuid,
    command_id uuid NOT NULL,
    PRIMARY KEY (snapshot_id, command_id)
);

CREATE INDEX snapshot_export_expired_channels_command_idx
    ON snapshot_export_expired_channels (command_id);
CREATE INDEX snapshot_export_expired_channels_channel_idx
    ON snapshot_export_expired_channels (snapshot_id, channel_id);

-- 2 is SNAPSHOT_EXPORT_STATE_EXPORTING.
CREATE INDEX snapshots_export_started_at_idx ON snapshots (export_started_at, snapshot_id) WHERE export_state = 2;

-- A rollback release omits the timestamp. Clear it when an attempt ends
-- or when an older writer replaces an active attempt without setting the
-- new time. Current claims always leave EXPORTING before replacing an
-- active attempt, so an explicit new timestamp is preserved even when
-- two claims use the same clock reading.
-- +goose StatementBegin
CREATE FUNCTION clear_snapshot_export_started_at() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    NEW.export_started_at := NULL;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd

CREATE TRIGGER clear_snapshot_export_started_at
    BEFORE UPDATE OF export_state, export_command_id ON snapshots FOR EACH ROW
    WHEN ((OLD.export_state = 2 AND NEW.export_state <> 2) OR
        (NEW.export_state = 2 AND OLD.export_command_id IS DISTINCT FROM NEW.export_command_id
            AND OLD.export_started_at IS NOT DISTINCT FROM NEW.export_started_at))
    EXECUTE FUNCTION clear_snapshot_export_started_at();

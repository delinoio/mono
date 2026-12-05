-- SPDX-License-Identifier: FSL-1.1-ALv2
--
-- Keep the export owner device (export_device_id, migration 0024) in step
-- with the current export attempt when an application release that predates
-- that column writes the claim.
--
-- A release from before migration 0024 claims an export by updating
-- export_command_id and export_channel_id only. After an application
-- rollback and a later upgrade, such a claim on the device that holds the
-- original leaves the owner device of the previous attempt in the row. When
-- that earlier attempt ran on an imported copy's device B, the new attempt
-- (on the original's device A) is then judged on B's channel: the export
-- stays EXPORTING, a report from A cannot fail the abandoned attempt, and
-- no new command is dispatched.
--
-- The release that writes export_device_id also writes
-- export_owner_command_id with the command ID of the same claim. That marks
-- the owner as assigned for this attempt, so a claim that re-selects the
-- same copy device keeps it. The trigger below treats a claim as legacy when
-- it starts a new attempt (a new command or channel ID), leaves
-- export_device_id unchanged and does not carry a matching marker. It resets
-- the owner to the device that holds the original, which is where a
-- previous release always ran the attempt. A NULL result makes the server
-- fall back to snapshots.device_id, as it does for rows that name no owner.
--
-- A claim that changes export_device_id is an explicit assignment too, so
-- the release between migration 0024 and this migration, which sets the
-- owner without a marker, keeps working during a rolling deployment unless
-- it re-selects the unchanged owner. The trigger can be removed together
-- with the column once no release before migration 0024 may write the
-- table again.
--
-- The backfill marks every existing owner as assigned for the attempt that
-- the row names.

-- +goose Up

ALTER TABLE snapshots ADD COLUMN export_owner_command_id uuid;

UPDATE snapshots SET export_owner_command_id = export_command_id WHERE export_device_id IS NOT NULL AND export_command_id IS NOT NULL;

-- +goose StatementBegin
CREATE FUNCTION reset_legacy_snapshot_export_owner() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    NEW.export_device_id := NEW.device_id;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd

CREATE TRIGGER snapshots_legacy_export_claim_update
    BEFORE UPDATE OF export_command_id, export_channel_id ON snapshots FOR EACH ROW
    WHEN (NEW.export_command_id IS NOT NULL
        AND (NEW.export_command_id IS DISTINCT FROM OLD.export_command_id OR NEW.export_channel_id IS DISTINCT FROM OLD.export_channel_id)
        AND NEW.export_device_id IS NOT DISTINCT FROM OLD.export_device_id
        AND NEW.export_owner_command_id IS DISTINCT FROM NEW.export_command_id)
    EXECUTE FUNCTION reset_legacy_snapshot_export_owner();

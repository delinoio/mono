-- SPDX-License-Identifier: FSL-1.1-ALv2
--
-- Keep the export owner device that a release from between migrations 0024
-- and 0026 assigns when it selects the same device again.
--
-- That release claims an export by writing export_device_id together with
-- the new command and channel ID, but no export_owner_command_id marker.
-- The trigger of migration 0026 compares values only, so a retry on the
-- imported copy's device B that already ran the failed attempt looked like a
-- claim that omits the owner. It reset the owner to snapshots.device_id,
-- which is NULL after the original was detached, and B could not request
-- upload URLs.
--
-- PostgreSQL fires a column trigger when the column is in the UPDATE target
-- list, also when the value does not change. The trigger below therefore
-- knows that the claim assigned the owner and writes the marker for it.
-- BEFORE triggers run in name order, so its name must sort before
-- snapshots_legacy_export_claim_update, which then sees the marker and keeps
-- the owner. A claim that omits export_device_id does not fire it, and a
-- claim that changes the owner is already explicit for migration 0026.
--
-- Rows that were already reset are not repaired: the row no longer tells
-- which device the claim selected. The trigger can be removed together with
-- the marker column and the trigger of migration 0026.

-- +goose Up

-- +goose StatementBegin
CREATE FUNCTION mark_reselected_snapshot_export_owner() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    NEW.export_owner_command_id := NEW.export_command_id;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd

CREATE TRIGGER snapshots_explicit_export_owner_claim_update
    BEFORE UPDATE OF export_device_id ON snapshots FOR EACH ROW
    WHEN (NEW.export_command_id IS NOT NULL
        AND (NEW.export_command_id IS DISTINCT FROM OLD.export_command_id OR NEW.export_channel_id IS DISTINCT FROM OLD.export_channel_id)
        AND NEW.export_device_id IS NOT DISTINCT FROM OLD.export_device_id)
    EXECUTE FUNCTION mark_reselected_snapshot_export_owner();

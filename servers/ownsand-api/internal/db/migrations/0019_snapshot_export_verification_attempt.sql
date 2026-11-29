-- SPDX-License-Identifier: FSL-1.1-ALv2

-- +goose Up

-- A rollback writer can start a new attempt without touching the
-- verification columns. Discard the previous attempt's verification state
-- when the writer claims the new command.
-- +goose StatementBegin
CREATE FUNCTION reset_snapshot_export_verification() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    NEW.export_verified := false;
    NEW.export_verify_after := NULL;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd

-- 2 is SNAPSHOT_EXPORT_STATE_EXPORTING.
CREATE TRIGGER reset_snapshot_export_verification
    BEFORE UPDATE OF export_command_id ON snapshots
    FOR EACH ROW WHEN (NEW.export_state = 2 AND OLD.export_command_id IS DISTINCT FROM NEW.export_command_id)
    EXECUTE FUNCTION reset_snapshot_export_verification();

-- Existing deadlines do not identify the attempt that set them. Rearm
-- unverified exports so they get a full delay even if their writer already
-- replaced the command before this migration.
UPDATE snapshots SET export_verify_after = NULL
    WHERE NOT export_verified AND export_verify_after IS NOT NULL;

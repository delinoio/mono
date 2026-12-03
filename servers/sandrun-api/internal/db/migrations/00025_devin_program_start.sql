-- SPDX-License-Identifier: FSL-1.1-ALv2

-- +goose Up
-- Block lease writes during the backfill. A live lease means the old
-- workers have not drained. Operators also stop idle old instances.
LOCK TABLE instance_leases IN SHARE MODE;

-- +goose StatementBegin
DO $$
BEGIN
    IF EXISTS (SELECT FROM instance_leases WHERE lease_name = 'control-plane' AND expire_time > clock_timestamp()) THEN
        RAISE EXCEPTION 'stop pre-upgrade SandRun lease workers before migrating Devin program starts';
    END IF;
END
$$;
-- +goose StatementEnd

-- Stop all pre-upgrade lease workers before this backfill. A bound Devin
-- runner in PREPARING (2) or WARM (3) without a saved exec may have launched
-- the worker already, because older drivers sent the start without a
-- reserved exec ID. Devin's work.Source is 6. The driver retires these
-- runners through the same cleanup path as legacy Cursor starts.
UPDATE runners AS runner
SET legacy_cursor_start = true
FROM requests AS request
WHERE request.request_id = runner.request_id
    AND request.source = 6
    AND runner.state IN (2, 3)
    AND runner.ownsand_sandbox_id IS NOT NULL
    AND runner.program_exec_id IS NULL
    AND runner.pending_program_exec_id IS NULL;

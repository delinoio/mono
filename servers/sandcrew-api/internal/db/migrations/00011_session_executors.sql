-- SPDX-License-Identifier: FSL-1.1-ALv2

-- +goose Up
-- The original executor uses dev_session_id and already has workspace_path.
ALTER TABLE sessions
    ALTER COLUMN runner_profile_id DROP NOT NULL,
    ALTER COLUMN dev_session_id DROP NOT NULL,
    ADD COLUMN executor_kind smallint NOT NULL DEFAULT 1 CHECK (executor_kind IN (1, 2, 3)),
    ADD COLUMN ownsand_sandbox_id uuid,
    ADD COLUMN sandbox_owned boolean NOT NULL DEFAULT true,
    ADD COLUMN sandbox_spec_json jsonb,
    ADD COLUMN output_schema_json text NOT NULL DEFAULT '' CHECK (octet_length(output_schema_json) <= 65536),
    ADD COLUMN fallback_vendors integer[] NOT NULL DEFAULT '{}',
    ADD CONSTRAINT session_executor CHECK (
        (executor_kind = 1) = (runner_profile_id IS NOT NULL)
        AND (executor_kind = 1) = (dev_session_id IS NOT NULL)
        AND (executor_kind <> 1) = (ownsand_sandbox_id IS NOT NULL)
        AND (executor_kind = 2) = (sandbox_spec_json IS NOT NULL)
        AND (executor_kind <> 3) = sandbox_owned
    );

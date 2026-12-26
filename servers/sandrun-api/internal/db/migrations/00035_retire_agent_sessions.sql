-- SPDX-License-Identifier: FSL-1.1-ALv2

-- +goose Up
-- Keep the old tables for the previous binary and the VPS rollback probes.
-- Block concurrent admission while checking that the previous release drained
-- the work and its operators explicitly removed the configuration.
LOCK TABLE agent_integrations, runner_profiles, requests, runners, agent_claims, pending_agent_claims IN ACCESS EXCLUSIVE MODE;

-- +goose StatementBegin
DO $$
BEGIN
    IF EXISTS (SELECT FROM requests WHERE kind = 2 AND end_time IS NULL)
        OR EXISTS (SELECT FROM runners WHERE kind = 2 AND (end_time IS NULL OR sandbox_cleanup
            OR pending_program_exec_id IS NOT NULL OR legacy_cursor_start))
        OR EXISTS (SELECT FROM agent_claims WHERE state = 1)
        OR EXISTS (SELECT FROM pending_agent_claims) THEN
        RAISE EXCEPTION 'Drain agent sessions and settle all claims and sandbox cleanup with the previous SandRun release before upgrading';
    END IF;
    IF EXISTS (SELECT FROM runner_profiles WHERE workload_kind = 2 OR agent_integration_id IS NOT NULL)
        OR EXISTS (SELECT FROM agent_integrations) THEN
        RAISE EXCEPTION 'Delete agent profiles and integrations with the previous SandRun release before upgrading';
    END IF;
END
$$;
-- +goose StatementEnd

-- A previous binary can still be running during a rolling deployment. Reject
-- new integrations and active sessions while keeping terminal work readable.
ALTER TABLE agent_integrations ADD CONSTRAINT agent_integrations_retired CHECK (false);
ALTER TABLE runner_profiles ADD CONSTRAINT runner_profiles_supported_kind
    CHECK (workload_kind IN (1, 3) AND agent_integration_id IS NULL);
ALTER TABLE requests ADD CONSTRAINT requests_retired_agent_session CHECK (kind <> 2 OR end_time IS NOT NULL);
ALTER TABLE runners ADD CONSTRAINT runners_retired_agent_session CHECK (kind <> 2 OR end_time IS NOT NULL);

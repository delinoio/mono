-- SPDX-License-Identifier: FSL-1.1-ALv2

-- +goose Up
-- SandRun no longer runs Claude Code sessions (agent vendor 1), so a runner
-- profile of a Claude Code integration keeps no warm runners. Without this
-- change, the dispatcher would create sandboxes for the profile that no session
-- can use. No profile update can set the warm count again. The integrations,
-- the profiles and the credentials stay until an administrator deletes them.
UPDATE runner_profiles AS profile
SET warm_count = 0, warm_revision = gen_random_uuid()
FROM agent_integrations AS integration
WHERE integration.agent_integration_id = profile.agent_integration_id
    AND integration.vendor = 1
    AND profile.warm_count > 0;

-- SPDX-License-Identifier: FSL-1.1-ALv2

-- +goose Up
-- The stale-label flag of a runner, as a function for the same reason as
-- runner_group_stale (see migration 00026): the runner column list stays
-- short. A GitHub runner is stale when the label of its registration differs
-- from the current `runs-on` label of its profile (`sandrun-<profile name>`,
-- the rule of profile.GitHubLabel), which happens after a profile rename.
-- GitHub schedules a job by label, so such a runner cannot take a job that
-- uses the current label. A runner without a github_runners row is never stale.
-- +goose StatementBegin
CREATE FUNCTION runner_label_stale(p_runner_id uuid) RETURNS boolean LANGUAGE sql STABLE AS $$
    SELECT COALESCE((SELECT lower(g.github_label) <> lower('sandrun-' || p.name)
        FROM github_runners g
        JOIN runners r ON r.runner_id = g.runner_id
        JOIN runner_profiles p ON p.runner_profile_id = r.runner_profile_id
        WHERE g.runner_id = p_runner_id), false)
$$;
-- +goose StatementEnd

-- +goose Down
DROP FUNCTION runner_label_stale(uuid);

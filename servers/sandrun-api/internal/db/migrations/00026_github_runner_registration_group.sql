-- SPDX-License-Identifier: FSL-1.1-ALv2

-- +goose Up
-- The GitHub runner group that the JIT registration of a runner used. 0 means
-- unknown (rows from before this column and rows written by older processes),
-- which keeps the coverage rule that ignores the group.
ALTER TABLE github_runners ADD COLUMN registered_runner_group_id bigint NOT NULL DEFAULT 0;

-- The stale-group flag of a runner, as a function so that the runner column
-- list stays short: tests and operators find runner queries by their text in
-- pg_stat_activity, which truncates long statements. A runner is stale when its
-- known registration group differs from the current group of its installation.
-- +goose StatementBegin
CREATE FUNCTION runner_group_stale(p_runner_id uuid) RETURNS boolean LANGUAGE sql STABLE AS $$
    SELECT COALESCE((SELECT g.registered_runner_group_id <> 0 AND g.registered_runner_group_id <> i.github_runner_group_id
        FROM github_runners g
        JOIN runners r ON r.runner_id = g.runner_id
        JOIN github_installations i ON i.organization_id = r.organization_id AND i.github_installation_id::text = r.pool_key
        WHERE g.runner_id = p_runner_id), false)
$$;
-- +goose StatementEnd

-- +goose Down
DROP FUNCTION runner_group_stale(uuid);
ALTER TABLE github_runners DROP COLUMN registered_runner_group_id;

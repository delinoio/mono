-- SPDX-License-Identifier: FSL-1.1-ALv2

-- +goose Up
-- A DEV_SESSION request keeps the profile name, guest OS and workspace path of
-- its profile as of the creation, so a session that was canceled while queued
-- can still report them after its runner profile is deleted (a request has no
-- runner then to supply the guest OS and workspace path, and
-- requests.runner_profile_id has no foreign key). NULL means that no snapshot
-- exists: requests of other kinds, and dev sessions whose profile was deleted
-- before this migration.
ALTER TABLE requests
    ADD COLUMN dev_profile_name text,
    ADD COLUMN dev_guest_os smallint,
    ADD COLUMN dev_workspace_path text;

-- Backfill the dev sessions whose profile still exists. The touch trigger
-- stays off, because the backfill changes no observable request state and
-- must not advance change_seq or watch_xact_id, which would replay every dev
-- session to the watchers. The table lock of the migration excludes
-- concurrent writes in the meantime.
ALTER TABLE requests DISABLE TRIGGER requests_touch;
UPDATE requests AS request
SET dev_profile_name = profile.name, dev_guest_os = profile.guest_os, dev_workspace_path = profile.workspace_path
FROM runner_profiles AS profile
WHERE request.kind = 3
    AND profile.organization_id = request.organization_id
    AND profile.runner_profile_id = request.runner_profile_id;
ALTER TABLE requests ENABLE TRIGGER requests_touch;

-- +goose Down
ALTER TABLE requests
    DROP COLUMN dev_workspace_path,
    DROP COLUMN dev_guest_os,
    DROP COLUMN dev_profile_name;

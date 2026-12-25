-- SPDX-License-Identifier: FSL-1.1-ALv2
-- +goose Up
-- dev_state holds the last SandRun RequestState number that the server saw.
-- workspace_path is the guest directory that holds the bridge state directory.
-- dev_cleanup is true from the end of a session by SandCrew until SandRun
-- deleted its dev session. waiting_since starts the pause delay.
-- runtime is the bookkeeping of the state machine (sessions.Runtime). It uses
-- json, not jsonb, because identifiers of the guest can contain U+0000, which
-- jsonb cannot hold. Nothing wrote agent_options before this migration.
ALTER TABLE sessions
    ADD COLUMN dev_state smallint NOT NULL DEFAULT 1,
    ADD COLUMN workspace_path text NOT NULL DEFAULT '',
    ADD COLUMN dev_cleanup boolean NOT NULL DEFAULT false,
    ADD COLUMN waiting_since timestamptz,
    ADD COLUMN runtime json NOT NULL DEFAULT '{}',
    ALTER COLUMN agent_options TYPE json USING agent_options::json;
CREATE INDEX sessions_agent_options ON sessions (organization_id, vendor, created_at DESC) WHERE agent_options IS NOT NULL;
CREATE INDEX sessions_credentials ON sessions (vendor_credential_id);

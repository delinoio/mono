-- SPDX-License-Identifier: FSL-1.1-ALv2
--
-- Shared account profiles, user preferences, personal data exports and account
-- audit events. Owning contract: docs/servers-accounts-api-foundation.md.
-- Identifiers are UUID v7; user IDs are Logto `sub` values.

-- +goose Up

CREATE TABLE account_profiles (
    user_id text PRIMARY KEY,
    display_name text NOT NULL DEFAULT '',
    username text NOT NULL DEFAULT '',
    avatar_url text NOT NULL DEFAULT '',
    create_time timestamptz NOT NULL,
    update_time timestamptz NOT NULL
);

CREATE UNIQUE INDEX account_profiles_username_unique
    ON account_profiles (lower(username)) WHERE username <> '';

CREATE TABLE account_preferences (
    user_id text PRIMARY KEY,
    language text NOT NULL DEFAULT '',
    time_zone text NOT NULL DEFAULT '',
    appearance text NOT NULL DEFAULT 'system'
        CHECK (appearance IN ('system', 'light', 'dark')),
    billing_and_account_notices_enabled boolean NOT NULL DEFAULT true,
    product_updates_enabled boolean NOT NULL DEFAULT false,
    update_time timestamptz NOT NULL
);

CREATE TABLE account_data_exports (
    export_id uuid PRIMARY KEY,
    user_id text NOT NULL,
    status text NOT NULL CHECK (status IN ('pending', 'completed', 'failed')),
    recipient_email text NOT NULL DEFAULT '',
    payload text NOT NULL DEFAULT '',
    lease_until timestamptz,
    attempt_token uuid,
    attempt_count integer NOT NULL DEFAULT 0,
    create_time timestamptz NOT NULL
);

CREATE INDEX account_data_exports_by_user
    ON account_data_exports (user_id, create_time DESC, export_id DESC);

CREATE TABLE account_audit_events (
    audit_event_id uuid PRIMARY KEY,
    user_id text NOT NULL,
    kind text NOT NULL,
    details jsonb NOT NULL DEFAULT '{}'::jsonb,
    create_time timestamptz NOT NULL
);

CREATE INDEX account_audit_events_by_user
    ON account_audit_events (user_id, audit_event_id);

CREATE TABLE account_deletions (
    user_id text PRIMARY KEY,
    request_time timestamptz NOT NULL,
    complete_time timestamptz
);

CREATE INDEX account_deletions_pending
    ON account_deletions (request_time, user_id)
    WHERE complete_time IS NULL;

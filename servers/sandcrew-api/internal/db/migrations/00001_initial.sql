-- SPDX-License-Identifier: FSL-1.1-ALv2
-- Enum numbers follow delino.sandcrew.v1. SandRun identifiers are external.
-- +goose Up
CREATE TABLE organization_settings (
    organization_id uuid PRIMARY KEY,
    allowed_runner_profile_ids uuid[] NOT NULL DEFAULT '{}',
    pause_delay_seconds integer NOT NULL DEFAULT 600 CHECK (pause_delay_seconds BETWEEN 60 AND 86400),
    paused_session_retention_days integer DEFAULT 30 CHECK (paused_session_retention_days BETWEEN 1 AND 365),
    updated_by text NOT NULL,
    update_time timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE vendor_credentials (
    vendor_credential_id uuid PRIMARY KEY,
    organization_id uuid NOT NULL,
    scope smallint NOT NULL CHECK (scope IN (1, 2)),
    owner_user_id text CHECK (owner_user_id <> ''),
    vendor smallint NOT NULL CHECK (vendor IN (1, 2)),
    kind smallint NOT NULL,
    ciphertext bytea NOT NULL,
    key_id text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    value_set_at timestamptz NOT NULL DEFAULT now(),
    user_generation bigint NOT NULL DEFAULT 1 CHECK (user_generation >= 1),
    updated_by_user_id text NOT NULL CHECK (updated_by_user_id <> ''),
    update_source smallint NOT NULL DEFAULT 1 CHECK (update_source IN (1, 2)),
    CHECK ((scope = 1) = (owner_user_id IS NULL)),
    CHECK (kind = 1 OR (vendor = 1 AND kind = 2) OR (vendor = 2 AND kind = 3)),
    CHECK (update_source = 1 OR kind = 3),
    UNIQUE NULLS NOT DISTINCT (organization_id, scope, owner_user_id, vendor)
);

CREATE TABLE session_secrets (
    session_secret_id uuid PRIMARY KEY,
    organization_id uuid NOT NULL,
    owner_user_id text NOT NULL CHECK (owner_user_id <> ''),
    name text NOT NULL CHECK (name ~ '^[A-Za-z_][A-Za-z0-9_]{0,127}$'
        AND upper(name) !~ '^SANDCREW_' AND upper(name) NOT IN
        ('ANTHROPIC_API_KEY','CLAUDE_CODE_OAUTH_TOKEN','OPENAI_API_KEY','CODEX_API_KEY','CODEX_HOME','IS_SANDBOX')),
    ciphertext bytea NOT NULL,
    key_id text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    value_set_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (organization_id, owner_user_id, name)
);

CREATE TABLE sessions (
    session_id uuid PRIMARY KEY,
    organization_id uuid NOT NULL,
    owner_user_id text NOT NULL CHECK (owner_user_id <> ''),
    label text NOT NULL DEFAULT '',
    vendor smallint NOT NULL CHECK (vendor IN (1, 2)),
    runner_profile_id uuid NOT NULL,
    guest_os smallint NOT NULL CHECK (guest_os BETWEEN 1 AND 3),
    dev_session_id uuid NOT NULL UNIQUE,
    state smallint NOT NULL CHECK (state BETWEEN 1 AND 10),
    end_reason smallint CHECK (end_reason BETWEEN 1 AND 8),
    permission_mode smallint NOT NULL DEFAULT 1 CHECK (permission_mode IN (1, 2)),
    -- Keep selection history even when the credential or predecessor is deleted.
    vendor_credential_id uuid NOT NULL,
    user_generation bigint NOT NULL CHECK (user_generation >= 1),
    previous_session_id uuid,
    client_request_id uuid NOT NULL,
    request_fingerprint bytea NOT NULL,
    bridge_version text,
    protocol_major integer,
    protocol_minor integer,
    agent_version text,
    last_sequence bigint NOT NULL DEFAULT 0 CHECK (last_sequence >= 0),
    log_end_offset bigint NOT NULL DEFAULT 0 CHECK (log_end_offset >= 0),
    bridge_exec_id uuid,
    stdout_offset bigint NOT NULL DEFAULT 0 CHECK (stdout_offset >= 0),
    created_at timestamptz NOT NULL DEFAULT now(),
    started_at timestamptz,
    paused_at timestamptz,
    scheduled_deletion_at timestamptz,
    ended_at timestamptz,
    agent_options jsonb,
    CHECK ((state = 10) = (end_reason IS NOT NULL) AND (state = 10) = (ended_at IS NOT NULL)),
    UNIQUE (organization_id, owner_user_id, client_request_id)
);
CREATE INDEX sessions_list ON sessions (organization_id, created_at DESC, session_id DESC);
CREATE INDEX sessions_timers ON sessions (state, scheduled_deletion_at) WHERE state <> 10;

CREATE TABLE session_creation_intents (
    session_id uuid PRIMARY KEY,
    organization_id uuid NOT NULL,
    owner_user_id text NOT NULL,
    client_request_id uuid NOT NULL,
    request_fingerprint bytea NOT NULL,
    validated_request jsonb NOT NULL,
    first_input bytea NOT NULL CHECK (octet_length(first_input) BETWEEN 1 AND 1048576),
    phase text NOT NULL DEFAULT 'PENDING' CHECK (phase IN ('PENDING','CLEANUP')),
    attempted_at timestamptz,
    dev_session_id uuid,
    created_at timestamptz NOT NULL DEFAULT now(),
    CHECK ((phase = 'CLEANUP') = (dev_session_id IS NOT NULL)),
    UNIQUE (organization_id, owner_user_id, client_request_id)
);
CREATE INDEX creation_recovery ON session_creation_intents (attempted_at);

CREATE TABLE session_secret_selections (
    session_id uuid REFERENCES sessions ON DELETE CASCADE,
    session_secret_id uuid REFERENCES session_secrets ON DELETE CASCADE,
    PRIMARY KEY (session_id, session_secret_id)
);
CREATE INDEX selections_secret ON session_secret_selections (session_secret_id);

CREATE TABLE pending_inputs (
    input_id uuid PRIMARY KEY,
    session_id uuid NOT NULL REFERENCES sessions ON DELETE CASCADE,
    encoded_input bytea NOT NULL CHECK (octet_length(encoded_input) BETWEEN 1 AND 1048576),
    created_at timestamptz NOT NULL DEFAULT now(),
    written_at timestamptz
);
CREATE INDEX pending_delivery ON pending_inputs (session_id, input_id);

CREATE TABLE input_idempotency (
    session_id uuid REFERENCES sessions ON DELETE CASCADE,
    client_message_id uuid,
    result bytea NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (session_id, client_message_id)
);
CREATE INDEX input_expiry ON input_idempotency (created_at);

CREATE TABLE transcript_tail (
    session_id uuid REFERENCES sessions ON DELETE CASCADE,
    sequence bigint CHECK (sequence > 0),
    event bytea NOT NULL,
    size integer NOT NULL CHECK (size = octet_length(event) AND size > 0),
    PRIMARY KEY (session_id, sequence)
);
CREATE TABLE transcript_chunks (
    chunk_id uuid PRIMARY KEY,
    session_id uuid NOT NULL REFERENCES sessions ON DELETE CASCADE,
    first_sequence bigint NOT NULL CHECK (first_sequence > 0),
    last_sequence bigint NOT NULL CHECK (last_sequence >= first_sequence),
    object_key text NOT NULL UNIQUE,
    size bigint NOT NULL CHECK (size > 0),
    UNIQUE (session_id, first_sequence)
);
CREATE TABLE transcript_uploads (
    upload_id uuid PRIMARY KEY,
    session_id uuid NOT NULL REFERENCES sessions ON DELETE CASCADE,
    first_sequence bigint NOT NULL CHECK (first_sequence > 0),
    last_sequence bigint NOT NULL CHECK (last_sequence >= first_sequence),
    object_key text NOT NULL UNIQUE,
    size bigint NOT NULL CHECK (size > 0),
    attempted_at timestamptz NOT NULL DEFAULT clock_timestamp()
);
CREATE INDEX upload_ranges ON transcript_uploads (session_id, first_sequence, last_sequence);

CREATE TABLE pending_object_deletions (
    object_key text PRIMARY KEY,
    created_at timestamptz NOT NULL DEFAULT now(),
    not_before timestamptz NOT NULL,
    attempts integer NOT NULL DEFAULT 0 CHECK (attempts >= 0)
);
CREATE INDEX due_deletions ON pending_object_deletions (not_before);

-- Queue both kinds of object before cascades remove their only references.
-- This applies to owner deletion and membership reconciliation alike.
-- +goose StatementBegin
CREATE FUNCTION queue_session_objects() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    INSERT INTO pending_object_deletions (object_key, not_before)
        SELECT object_key, clock_timestamp() FROM transcript_chunks WHERE session_id = OLD.session_id
        UNION ALL
        SELECT object_key, attempted_at + interval '60 seconds' FROM transcript_uploads WHERE session_id = OLD.session_id;
    RETURN OLD;
END;
$$;
-- +goose StatementEnd
CREATE TRIGGER before_session_delete BEFORE DELETE ON sessions
    FOR EACH ROW EXECUTE FUNCTION queue_session_objects();

CREATE TABLE push_subscriptions (
    push_subscription_id uuid PRIMARY KEY,
    user_id text NOT NULL CHECK (user_id <> ''),
    endpoint text NOT NULL UNIQUE,
    ciphertext bytea NOT NULL,
    key_id text NOT NULL,
    label text NOT NULL DEFAULT '',
    user_agent_summary text NOT NULL DEFAULT '',
    created_at timestamptz NOT NULL DEFAULT now(),
    last_success_at timestamptz
);
CREATE INDEX subscriptions_user ON push_subscriptions (user_id);
CREATE TABLE session_viewers (
    instance_id text,
    stream_id uuid,
    session_id uuid NOT NULL REFERENCES sessions ON DELETE CASCADE,
    user_id text NOT NULL,
    heartbeat_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (instance_id, stream_id)
);
CREATE INDEX active_viewers ON session_viewers (session_id, user_id, heartbeat_at);
CREATE TABLE lease (
    lease_name text PRIMARY KEY,
    holder text NOT NULL,
    expire_time timestamptz NOT NULL
);

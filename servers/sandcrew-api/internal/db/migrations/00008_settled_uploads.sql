-- SPDX-License-Identifier: FSL-1.1-ALv2
-- +goose Up
-- An upload request with an unknown outcome can create its object at any later
-- time. A key is settled only when that cannot happen: the store confirmed the
-- upload, or no request was sent. The sweeper never retires the row of a key that
-- is not settled. Rows from before this migration have an unknown outcome.
ALTER TABLE transcript_uploads ADD COLUMN settled boolean NOT NULL DEFAULT false;
ALTER TABLE pending_object_deletions ADD COLUMN settled boolean NOT NULL DEFAULT false;

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION queue_session_objects() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    -- A chunk row exists only after the store confirmed its upload.
    INSERT INTO pending_object_deletions (object_key, not_before, settled)
        SELECT object_key, clock_timestamp(), true FROM transcript_chunks WHERE session_id = OLD.session_id
        UNION ALL
        SELECT object_key, attempted_at + interval '60 seconds', settled FROM transcript_uploads WHERE session_id = OLD.session_id;
    RETURN OLD;
END;
$$;
-- +goose StatementEnd

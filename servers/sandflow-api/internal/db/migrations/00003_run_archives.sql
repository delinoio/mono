-- SPDX-License-Identifier: FSL-1.1-ALv2
-- +goose Up
ALTER TABLE runs
    ALTER COLUMN state DROP NOT NULL,
    ADD COLUMN archive_sha256 bytea,
    ADD COLUMN archive_size integer,
    ADD COLUMN archive_after timestamptz DEFAULT now(),
    ADD CONSTRAINT run_storage CHECK (
        (state IS NOT NULL AND archive_sha256 IS NULL AND archive_size IS NULL)
        OR (state IS NULL AND archive_sha256 IS NOT NULL AND octet_length(archive_sha256) = 32
            AND archive_size IS NOT NULL AND archive_size > 0 AND due_at IS NULL
            AND lease_id IS NULL AND lease_until IS NULL AND archive_after IS NULL)
    );

-- The default queues old runs too. A waiting or paused run needs another
-- check only when the API or a worker saves a new state.
CREATE INDEX runs_archive_due ON runs (archive_after, run_id)
    WHERE due_at IS NULL AND lease_id IS NULL AND archive_after IS NOT NULL;

-- +goose StatementBegin
CREATE FUNCTION queue_run_archive() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    NEW.archive_after := now();
    RETURN NEW;
END;
$$;
-- +goose StatementEnd
CREATE TRIGGER queue_run_archive BEFORE UPDATE OF state ON runs
    FOR EACH ROW WHEN (NEW.state IS NOT NULL AND NEW.due_at IS NULL)
    EXECUTE FUNCTION queue_run_archive();

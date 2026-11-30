-- SPDX-License-Identifier: FSL-1.1-ALv2

-- +goose Up

ALTER TABLE sandboxes
    ADD COLUMN create_time_ns_remainder smallint NOT NULL DEFAULT 0 CHECK (create_time_ns_remainder BETWEEN 0 AND 999),
    ADD COLUMN max_deadline_ns_remainder smallint NOT NULL DEFAULT 0 CHECK (max_deadline_ns_remainder BETWEEN 0 AND 999),
    ADD COLUMN idle_deadline_ns_remainder smallint NOT NULL DEFAULT 0 CHECK (idle_deadline_ns_remainder BETWEEN 0 AND 999),
    ADD COLUMN idle_deadline_precision_write boolean NOT NULL DEFAULT false;

-- Older writers update idle_deadline without its remainder. Clear the old
-- remainder even if the timestamps fall in the same microsecond. New writers
-- toggle idle_deadline_precision_write with each idle_deadline assignment,
-- including revision updates that keep the current deadline.
-- +goose StatementBegin
CREATE FUNCTION clear_legacy_idle_deadline_remainder() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    NEW.idle_deadline_ns_remainder := 0;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd

CREATE TRIGGER sandboxes_legacy_idle_deadline_update
    BEFORE UPDATE OF idle_deadline ON sandboxes FOR EACH ROW
    WHEN (NEW.idle_deadline_precision_write = OLD.idle_deadline_precision_write AND NEW.idle_deadline_ns_remainder <> 0)
    EXECUTE FUNCTION clear_legacy_idle_deadline_remainder();

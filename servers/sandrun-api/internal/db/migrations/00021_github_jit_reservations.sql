-- SPDX-License-Identifier: FSL-1.1-ALv2

-- +goose Up
-- Treat existing rows and rows from older processes as possibly attempted.
ALTER TABLE github_runners ADD COLUMN jit_not_attempted boolean NOT NULL DEFAULT false;

-- Old processes can reuse a reservation during a rolling deployment. Their
-- upsert clears the runner ID before they send JIT. Clear any proof of an
-- unstarted reservation so that unlink cannot settle this attempt.
-- +goose StatementBegin
CREATE FUNCTION clear_github_jit_reservation() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    NEW.jit_not_attempted := false;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd

CREATE TRIGGER clear_github_jit_reservation
    BEFORE UPDATE OF github_runner_id ON github_runners
    FOR EACH ROW WHEN (OLD.jit_not_attempted AND NEW.github_runner_id IS NULL)
    EXECUTE FUNCTION clear_github_jit_reservation();

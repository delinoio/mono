-- SPDX-License-Identifier: FSL-1.1-ALv2

-- +goose Up
-- Workaround for processes that still run the completion writer from before
-- migration 00020 (an instance that was rolled back or has not been replaced
-- yet). That writer upserts a check with "SET generation = EXCLUDED.generation,
-- check_after = EXCLUDED.check_after" and knows nothing about trim_surplus, so
-- a completion that lands on a rename-cleanup-only row (trim_surplus = false)
-- would leave the flag false and skip the surplus trim. Scope: only an update
-- that replaces the generation and moves check_after at the same time, which is
-- how a completion upsert looks. The current rename-only writer keeps
-- check_after, and the current completion writer already sets trim_surplus.
-- Remove this trigger when no supported rollback target is older than
-- migration 00020.
-- +goose StatementBegin
CREATE FUNCTION github_surplus_checks_legacy_completion_trim() RETURNS trigger AS $$
BEGIN
    IF NEW.generation IS DISTINCT FROM OLD.generation AND NEW.check_after IS DISTINCT FROM OLD.check_after THEN
        NEW.trim_surplus := true;
    END IF;
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;
-- +goose StatementEnd

CREATE TRIGGER github_surplus_checks_legacy_completion_trim
    BEFORE UPDATE ON github_surplus_checks
    FOR EACH ROW EXECUTE FUNCTION github_surplus_checks_legacy_completion_trim();

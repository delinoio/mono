-- SPDX-License-Identifier: FSL-1.1-ALv2
--
-- Keep the nanosecond remainder of a create key's expiry
-- (expire_time_ns_remainder, migration 0025) in step with the bound sandbox
-- when a release that predates that column writes the key.
--
-- A release from before migration 0025 inserts a key without the column
-- (the insert stores the default 0) and replaces an expired key with
-- ON CONFLICT DO UPDATE without touching the column (the update keeps the
-- remainder of the replaced key). During a rolling deployment or after an
-- application rollback and a later upgrade, such a key then expires up to
-- 999 ns early (remainder 0 for a sandbox that was created with a nonzero
-- creation remainder) or, after a replacement, at the remainder of the
-- earlier key instead of the remainder of the new sandbox. The API lookup
-- and the janitor compare (expire_time, expire_time_ns_remainder) pairs, so
-- both would judge the key against a wrong instant.
--
-- The key lifetime is 24 hours, a whole number of microseconds, so the
-- expiry remainder always equals the creation remainder of the bound
-- sandbox. The trigger below copies that remainder from the sandbox row when
-- a write leaves the column untouched:
--   * An insert that carries remainder 0. A release before migration 0025
--     cannot set the column. The current release writes 0 only for a
--     sandbox whose creation remainder is 0, so the copy changes nothing for it.
--   * An update of sandbox_id or expire_time that keeps the stored remainder.
--     A release before migration 0025 replaces a key this way. The current
--     release writes the remainder of the new sandbox, so the copy gives it
--     the value that it wrote anyway.
-- An insert with a nonzero remainder and an update that changes the
-- remainder set the column themselves and keep their value. A key whose
-- sandbox row does not exist keeps the supplied value (0 for a legacy
-- insert), as in the backfill of migration 0025. Both releases insert the
-- sandbox row before the key in the same transaction.
--
-- The trigger can be removed once no release before migration 0025 may
-- write the table again.

-- +goose Up

-- Block concurrent writers (the previous release, which can still run during a
-- rolling deployment) while the trigger and the one-time repair are installed,
-- so no legacy write falls between the repair and the trigger.
LOCK TABLE sandbox_create_keys IN SHARE ROW EXCLUSIVE MODE;

-- +goose StatementBegin
CREATE FUNCTION sync_sandbox_create_key_ns_remainder() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    sandbox_remainder smallint;
BEGIN
    SELECT create_time_ns_remainder INTO sandbox_remainder FROM sandboxes WHERE sandbox_id = NEW.sandbox_id;
    IF FOUND THEN
        NEW.expire_time_ns_remainder := sandbox_remainder;
    END IF;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd

CREATE TRIGGER sandbox_create_keys_legacy_insert
    BEFORE INSERT ON sandbox_create_keys FOR EACH ROW
    WHEN (NEW.expire_time_ns_remainder = 0)
    EXECUTE FUNCTION sync_sandbox_create_key_ns_remainder();

CREATE TRIGGER sandbox_create_keys_legacy_update
    BEFORE UPDATE OF sandbox_id, expire_time ON sandbox_create_keys FOR EACH ROW
    WHEN (NEW.expire_time_ns_remainder = OLD.expire_time_ns_remainder)
    EXECUTE FUNCTION sync_sandbox_create_key_ns_remainder();

-- One-time repair of the keys that a release from before migration 0025
-- wrote after that migration ran. Keys without a sandbox row keep their value.
UPDATE sandbox_create_keys k
SET expire_time_ns_remainder = s.create_time_ns_remainder
FROM sandboxes s
WHERE s.sandbox_id = k.sandbox_id AND s.create_time_ns_remainder <> k.expire_time_ns_remainder;

-- SPDX-License-Identifier: FSL-1.1-ALv2

-- +goose Up

-- expire_time is a timestamptz and keeps microseconds. The new column keeps the
-- remaining nanoseconds, so a key expires at the exact instant creation time
-- plus 24 hours. Compare (expire_time, expire_time_ns_remainder) pairs.
ALTER TABLE sandbox_create_keys
    ADD COLUMN expire_time_ns_remainder smallint NOT NULL DEFAULT 0 CHECK (expire_time_ns_remainder BETWEEN 0 AND 999);

-- Backfill: the key lifetime is 24 hours, a whole number of microseconds, so
-- the expiry has the nanosecond remainder of the creation time of the bound
-- sandbox. A key whose sandbox row no longer exists keeps remainder 0; its
-- expiry may then be up to 999 ns early, as before this migration.
UPDATE sandbox_create_keys k
SET expire_time_ns_remainder = s.create_time_ns_remainder
FROM sandboxes s
WHERE s.sandbox_id = k.sandbox_id AND s.create_time_ns_remainder <> 0;

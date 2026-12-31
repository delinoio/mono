-- SPDX-License-Identifier: FSL-1.1-ALv2

-- +goose Up

-- Keep the binding after the local membership projection is removed.
ALTER TABLE sandboxes
    ADD COLUMN lifetime_membership_id uuid,
    ADD COLUMN access_check_after timestamptz;

CREATE INDEX sandbox_access_check ON sandboxes (access_check_after)
    WHERE lifetime_membership_id IS NOT NULL AND end_time IS NULL;

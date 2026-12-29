-- SPDX-License-Identifier: FSL-1.1-ALv2

-- +goose Up

-- Wait for in-flight device writes and row locks before sweeping the table.
-- This prevents a concurrent removal from using the old trigger and missing
-- the backfill. Ordinary reads can continue until the migration commits.
LOCK TABLE devices IN EXCLUSIVE MODE;

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION scrub_removed_device() RETURNS trigger AS $$
BEGIN
    NEW.name := '';
    NEW.host_os := 0;
    NEW.arch := 0;
    NEW.agent_version := '';
    NEW.update_state := 0;
    NEW.update_target_version := '';
    NEW.pending_idle_since := NULL;
    NEW.capabilities := NULL;
    NEW.limit_vcpu_count := 0;
    NEW.limit_memory_mib := 0;
    NEW.limit_disk_gib := 0;
    NEW.vcpu_overcommit_percent := 100;
    NEW.limits_revision := 0;
    NEW.state_epoch := '';
    NEW.last_seen_time := NULL;
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;
-- +goose StatementEnd

-- Fire the updated trigger on existing REMOVED rows (state 3, as in 0005).
UPDATE devices SET state = state WHERE state = 3;

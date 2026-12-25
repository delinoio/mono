-- SPDX-License-Identifier: FSL-1.1-ALv2
--
-- Paused sandboxes without a VM. The owning contract is the Memory-state pause
-- section of docs/servers-ownsand-api-foundation.md.
--
--   memory_state_saved             true for a PAUSED sandbox whose agent
--                                  reported that the memory state is saved on
--                                  the device disk. It then uses no vCPU and no
--                                  memory of the device. The column has a
--                                  meaning only while agent_state is PAUSED.
--   resume_reservation_command_ids the resume commands that keep the vCPUs and
--                                  the memory of such a sandbox reserved. Each
--                                  command adds and removes only its own ID, so
--                                  the reservation ends with the last command
--                                  that has an outcome.
--
-- The previous release ignores both columns: it counts the vCPUs and the memory
-- of every paused sandbox, which reserves too much and never too little. It can
-- also leave stale values after a rollback. A stale memory_state_saved is
-- corrected by the first state report of the device, and a stale reservation by
-- the fence that the report sends.

-- +goose Up
ALTER TABLE sandboxes ADD COLUMN memory_state_saved boolean NOT NULL DEFAULT false;
ALTER TABLE sandboxes ADD COLUMN resume_reservation_command_ids uuid[] NOT NULL DEFAULT '{}';
CREATE INDEX sandboxes_resume_reservation_idx
    ON sandboxes (device_id) WHERE resume_reservation_command_ids <> '{}';

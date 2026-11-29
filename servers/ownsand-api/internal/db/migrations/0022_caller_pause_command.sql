-- SPDX-License-Identifier: FSL-1.1-ALv2

-- +goose Up

ALTER TABLE sandboxes ADD COLUMN caller_pause_command_id uuid;
CREATE UNIQUE INDEX sandboxes_caller_pause_command_id_idx
    ON sandboxes (caller_pause_command_id) WHERE caller_pause_command_id IS NOT NULL;

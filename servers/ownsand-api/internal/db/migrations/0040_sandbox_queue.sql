-- SPDX-License-Identifier: FSL-1.1-ALv2

-- +goose Up

-- A queue entry owns no capacity. It can also end without ever reaching a device.
ALTER TABLE sandboxes
    ALTER COLUMN device_id DROP NOT NULL,
    ADD COLUMN priority smallint NOT NULL DEFAULT 2 CHECK (priority BETWEEN 1 AND 3),
    ADD COLUMN queue_deadline timestamptz,
    ADD COLUMN queue_deadline_ns_remainder smallint NOT NULL DEFAULT 0 CHECK (queue_deadline_ns_remainder BETWEEN 0 AND 999),
    ADD COLUMN requested_device_id uuid,
    ADD COLUMN requested_host_os smallint,
    ADD COLUMN requested_arch smallint,
    ADD CONSTRAINT sandbox_assignment CHECK (
        CASE WHEN agent_state = 8 THEN device_id IS NULL AND queue_deadline IS NOT NULL
             ELSE device_id IS NOT NULL OR agent_state IN (5, 6) END
    );

CREATE INDEX sandbox_queue_order ON sandboxes
    (organization_id, priority DESC, create_time, create_time_ns_remainder, sandbox_id)
    WHERE agent_state = 8;

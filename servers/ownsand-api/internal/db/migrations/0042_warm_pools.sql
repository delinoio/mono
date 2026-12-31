-- SPDX-License-Identifier: FSL-1.1-ALv2

-- +goose Up

CREATE TABLE warm_pools (
    warm_pool_id uuid PRIMARY KEY,
    organization_id uuid NOT NULL REFERENCES organizations ON DELETE CASCADE,
    name text NOT NULL,
    -- Source IDs are retained when automatic device cleanup removes a source.
    snapshot_id uuid,
    template_id uuid,
    -- Serialized WarmPool. Live inventory counts are always computed on read.
    configuration bytea NOT NULL,
    deleted_at timestamptz
);
CREATE UNIQUE INDEX warm_pool_active_name ON warm_pools (organization_id, name) WHERE deleted_at IS NULL;
CREATE INDEX warm_pool_page ON warm_pools (organization_id, warm_pool_id) WHERE deleted_at IS NULL;
CREATE INDEX warm_pool_snapshot ON warm_pools (snapshot_id) WHERE deleted_at IS NULL;
CREATE INDEX warm_pool_template ON warm_pools (template_id) WHERE deleted_at IS NULL;

ALTER TABLE sandboxes
    ADD COLUMN warm_pool_id uuid,
    ADD COLUMN warm_evicted_at timestamptz,
    ADD COLUMN warm_unclaimed boolean NOT NULL DEFAULT false,
    ADD CONSTRAINT warm_inventory CHECK (NOT warm_unclaimed OR (warm_pool_id IS NOT NULL AND NOT managed));

CREATE INDEX warm_pool_inventory ON sandboxes (warm_pool_id, agent_state)
    WHERE warm_unclaimed AND agent_state IN (1, 2, 3, 4);
CREATE INDEX warm_device_inventory ON sandboxes (organization_id, device_id)
    WHERE warm_unclaimed AND agent_state IN (1, 2);
CREATE INDEX warm_eviction_retry ON sandboxes (organization_id, warm_evicted_at) WHERE warm_evicted_at IS NOT NULL;

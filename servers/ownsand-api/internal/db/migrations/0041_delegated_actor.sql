-- SPDX-License-Identifier: FSL-1.1-ALv2

-- +goose Up

-- Agent confirmation can complete a delegated delete after the RPC ends.
ALTER TABLE sandboxes ADD COLUMN delete_client_id text NOT NULL DEFAULT '';
ALTER TABLE audit_events ADD COLUMN client_id text;

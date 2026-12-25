-- SPDX-License-Identifier: FSL-1.1-ALv2

-- +goose Up
-- Existing events and writers from earlier releases omit the calling service.
ALTER TABLE audit_events ADD COLUMN actor_client_id text;

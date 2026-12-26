-- SPDX-License-Identifier: FSL-1.1-ALv2
-- +goose Up
-- The empty client ID preserves direct access for pre-delegation sessions.
ALTER TABLE sessions ADD COLUMN delegate_client_id text NOT NULL DEFAULT '';

-- SPDX-License-Identifier: FSL-1.1-ALv2

-- +goose Up
ALTER TABLE pending_inputs ADD COLUMN prompt_client_message_id uuid;

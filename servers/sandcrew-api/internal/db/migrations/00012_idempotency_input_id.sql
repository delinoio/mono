-- SPDX-License-Identifier: FSL-1.1-ALv2

-- +goose Up
ALTER TABLE input_idempotency ADD COLUMN input_id uuid;

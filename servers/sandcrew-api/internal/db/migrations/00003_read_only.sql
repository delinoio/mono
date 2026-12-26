-- SPDX-License-Identifier: FSL-1.1-ALv2
-- +goose Up
ALTER TABLE sessions
    DROP CONSTRAINT sessions_permission_mode_check,
    ADD CONSTRAINT sessions_permission_mode_check CHECK (permission_mode IN (1, 2, 3));

-- SPDX-License-Identifier: FSL-1.1-ALv2

-- +goose Up
ALTER TABLE organization_billing ADD COLUMN last_unlink_time timestamptz;

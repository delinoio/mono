-- SPDX-License-Identifier: FSL-1.1-ALv2

-- +goose Up
ALTER TABLE github_surplus_checks ADD COLUMN trim_surplus boolean NOT NULL DEFAULT true;

-- SPDX-License-Identifier: FSL-1.1-ALv2

-- +goose Up
-- settings_revision orders the organization settings for clients that hold
-- several responses of one organization (Organization.settings_revision). It
-- starts at 1 and UpdateOrganizationSettings increases it by one in the
-- transaction that changes a settings value, under the organization row lock.
-- Existing organizations start at 1.
ALTER TABLE organizations ADD COLUMN settings_revision bigint NOT NULL DEFAULT 1 CHECK (settings_revision > 0);

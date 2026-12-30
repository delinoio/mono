-- SPDX-License-Identifier: FSL-1.1-ALv2
-- Owning contract: docs/servers-accounts-api-foundation.md (Storage).

-- +goose Up

ALTER TABLE account_data_exports ADD COLUMN superseded boolean NOT NULL DEFAULT false;

-- SPDX-License-Identifier: FSL-1.1-ALv2
-- +goose Up
-- A retired intent belongs to a membership that ended. The recovery never adopts
-- it. It looks for the dev session by its label, deletes it and then the row.
ALTER TABLE session_creation_intents ADD COLUMN retired boolean NOT NULL DEFAULT false;

-- SPDX-License-Identifier: FSL-1.1-ALv2
--
-- Give each device an ordering token for its limits.
--
-- A save response can reach a client after a newer read of the same device.
-- Arrival times cannot tell a newer read from a delayed read that began before
-- the save committed, so the server numbers the limit changes. The limit
-- writer increments limits_revision in the same statement that changes the
-- limits, and Device.limits_revision returns the value on every read and on
-- every save response.
--
-- A device that exists already starts at revision 0. The column can be dropped
-- together with Device.limits_revision.

-- +goose Up
ALTER TABLE devices ADD COLUMN limits_revision bigint NOT NULL DEFAULT 0;

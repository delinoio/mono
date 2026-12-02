-- SPDX-License-Identifier: FSL-1.1-ALv2
--
-- Device that owns the current snapshot export attempt. The attempt's agent
-- channel (export_channel_id) belongs to this device. It is the original
-- device (snapshots.device_id) for most exports, and an imported copy's
-- device when the original is gone: the export retry of a snapshot whose
-- verification failed after its original device was removed runs on a
-- surviving copy. A channel ID alone does not name its device across a
-- control plane restart, so the owner device is stored with the attempt.
--
-- Rows that were exported before this migration always ran on the device
-- that held the original, so the backfill copies snapshots.device_id for
-- every row that names an owner channel. A row without an owner channel
-- (never exported, or an export from before migration 0004) stays NULL, and
-- the server falls back to snapshots.device_id for it.

-- +goose Up

ALTER TABLE snapshots ADD COLUMN export_device_id uuid;

UPDATE snapshots SET export_device_id = device_id WHERE export_channel_id IS NOT NULL AND device_id IS NOT NULL;

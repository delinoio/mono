-- SPDX-License-Identifier: FSL-1.1-ALv2

-- +goose Up
-- Runner profiles without a maximum lifetime (DEV_SESSION only).
--
-- The previous release reads max_ttl_ms into a type that cannot hold NULL, and
-- one unreadable profile stops every dispatcher pass of its organization. The
-- column therefore stays NOT NULL, and a profile with no_max_ttl holds the
-- placeholder 604800000 (7 days, the OwnSand limit) in it. The previous release
-- reads such a profile as one with a 7-day maximum lifetime and starts valid
-- sandboxes from it. When it writes another max_ttl_ms, it does not know
-- no_max_ttl, so a reader treats no_max_ttl as true only while max_ttl_ms still
-- holds the placeholder. Remove the placeholder, and make max_ttl_ms nullable
-- instead, only in a later migration after no release that ignores no_max_ttl
-- can run.
ALTER TABLE runner_profiles
    ADD COLUMN no_max_ttl boolean NOT NULL DEFAULT false,
    ADD CONSTRAINT runner_profiles_no_max_ttl CHECK (NOT no_max_ttl OR workload_kind = 3);

-- Dev session pause and resume. pause_time is the time of the last completed
-- pause. The two resume columns are set while a resume is in the queue or in
-- progress (RESUME_QUEUED = 10 and RESUMING = 11): the time that orders the
-- resume in the queue, and the time at which its maximum queue wait ends.
-- queue_time and queue_deadline keep the values of the creation. A resume
-- replaces priority, so the first one stores the priority of the creation in
-- creation_priority. NULL means that priority still holds it. Existing rows and
-- rows of the previous release hold NULL.
ALTER TABLE requests
    ADD COLUMN pause_time timestamptz,
    ADD COLUMN resume_queue_time timestamptz,
    ADD COLUMN resume_queue_deadline timestamptz,
    ADD COLUMN creation_priority smallint;

-- sandrunv1.DeviceState of the device that serves a dev session, as of the last
-- sandbox check of the runner driver. NULL means that no check found the device
-- offline.
ALTER TABLE runners ADD COLUMN device_state smallint;

-- requests_open_idx covers the open states of the previous release and stays
-- for it. This index covers the pause states too (PAUSING = 8, PAUSED = 9).
CREATE INDEX requests_non_terminal_idx ON requests (organization_id, state) WHERE state IN (1, 2, 3, 8, 9, 10, 11);
CREATE INDEX requests_resume_queue_idx ON requests (organization_id, priority, resume_queue_time, request_id) WHERE state = 10;

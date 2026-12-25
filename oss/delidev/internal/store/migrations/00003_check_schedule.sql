-- SPDX-License-Identifier: Apache-2.0
-- +goose Up
-- When the next check request of the subscription is due. It is null for an
-- endpoint with webhooks.
ALTER TABLE subscriptions ADD COLUMN next_check_at timestamptz;
CREATE INDEX subscriptions_next_check_at ON subscriptions (next_check_at) WHERE next_check_at IS NOT NULL;
-- Service 6 is SEARCH_CONSOLE with a check each day, and 7 is SUPABASE with a
-- check each hour. Event source 2 is CHECK_REQUEST.
UPDATE subscriptions s
SET next_check_at = s.created_at + CASE e.service WHEN 6 THEN interval '1 day' ELSE interval '1 hour' END
FROM endpoints e
WHERE e.id = s.endpoint_id AND e.event_source = 2 AND e.service IN (6, 7);
-- When the device got its last check request. It receives at most one each hour.
ALTER TABLE devices ADD COLUMN last_check_at timestamptz;

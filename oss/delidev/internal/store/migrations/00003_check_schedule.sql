-- SPDX-License-Identifier: Apache-2.0
-- +goose Up
-- When the next check request of the subscription is due. It is null for an
-- endpoint with webhooks.
ALTER TABLE subscriptions ADD COLUMN next_check_at timestamptz;
CREATE INDEX subscriptions_next_check_at ON subscriptions (next_check_at) WHERE next_check_at IS NOT NULL;
-- When the device got its last check request. It receives at most one each hour.
ALTER TABLE devices ADD COLUMN last_check_at timestamptz;

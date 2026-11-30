-- SPDX-License-Identifier: FSL-1.1-ALv2

-- +goose Up
CREATE TABLE pending_subscription_cancellations (
    paddle_subscription_id text PRIMARY KEY,
    paddle_event_id text NOT NULL REFERENCES paddle_events (paddle_event_id),
    paddle_update_time timestamptz
);

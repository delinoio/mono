-- SPDX-License-Identifier: FSL-1.1-ALv2

-- +goose Up
CREATE TABLE applied_subscription_payments (
    paddle_transaction_id text PRIMARY KEY,
    billing_account_id uuid NOT NULL REFERENCES billing_accounts (billing_account_id),
    paddle_event_id text NOT NULL REFERENCES paddle_events (paddle_event_id),
    apply_time timestamptz NOT NULL
);

-- SPDX-License-Identifier: FSL-1.1-ALv2
-- See docs/servers-accounts-api-foundation.md, Payments and credits.
-- +goose Up

ALTER TABLE top_ups ADD COLUMN retry_after timestamptz;

-- The pre-launch cutover retires only Polar UUIDs. Drain the old workers and
-- cancel remote test subscriptions before migration. Keep grants and history.
UPDATE top_ups SET status = 'failed', failure_reason = 'no_subscription', update_time = now()
    WHERE status IN ('pending', 'charging', 'charged', 'unknown')
      AND paddle_subscription_id ~* '^[a-f0-9]{8}-[a-f0-9-]{27}$';

UPDATE subscriptions SET status = 'canceled', cancel_at_period_end = false,
    current_period_end = NULL, checkout_transaction_id = NULL,
    paddle_customer_id = NULL, paddle_subscription_id = NULL, paddle_update_time = NULL, update_time = now()
    WHERE paddle_subscription_id ~* '^[a-f0-9]{8}-[a-f0-9-]{27}$'
       OR checkout_transaction_id ~* '^[a-f0-9]{8}-[a-f0-9-]{27}$';
